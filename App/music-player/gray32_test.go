package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"c1device"
)

type fakeEPDSession struct {
	grayCalls []c1device.GrayOptions
	bwCalls   []bool
	closed    bool
	failGray  error
	failBW    error
}

func (f *fakeEPDSession) DrawStaticGray32(_ c1device.Gray32Frame, opts c1device.GrayOptions) error {
	if f.failGray != nil {
		return f.failGray
	}
	copied := opts
	if opts.Region != nil {
		r := *opts.Region
		copied.Region = &r
	}
	f.grayCalls = append(f.grayCalls, copied)
	return nil
}

func (f *fakeEPDSession) DrawFastBW(_ c1device.Frame, forceWhite bool) error {
	if f.failBW != nil {
		return f.failBW
	}
	f.bwCalls = append(f.bwCalls, forceWhite)
	return nil
}

func (f *fakeEPDSession) Close() error {
	f.closed = true
	return nil
}

type fakeBWPlatform struct {
	draws []bool
}

func (f *fakeBWPlatform) Draw(_ c1device.Frame, full bool) error {
	f.draws = append(f.draws, full)
	return nil
}
func (f *fakeBWPlatform) Events() <-chan c1device.Event { return nil }
func (f *fakeBWPlatform) Close() error                  { return nil }

func TestRenderMusicGray32PreservesAlbumGradientsAndMargins(t *testing.T) {
	face, small := uiTestFaces(t)
	gradient := image.NewGray(image.Rect(0, 0, defaultCoverSize, defaultCoverSize))
	for y := 0; y < defaultCoverSize; y++ {
		for x := 0; x < defaultCoverSize; x++ {
			gradient.SetGray(x, y, color.Gray{Y: uint8(x * 255 / (defaultCoverSize - 1))})
		}
	}
	state := appState{
		tracks:        []Track{{Title: "灰阶测试歌曲", Path: "test.flac"}},
		current:       0,
		selected:      0,
		playing:       true,
		position:      42 * time.Second,
		duration:      180 * time.Second,
		volume:        60,
		cover:         gradient,
		graySupported: true,
		grayMode:      true,
	}
	ranks := renderMusicGray32(state, face, small)

	// Verify smooth mid-gray ranks exist inside the cover area (not quantized to 0/31).
	seenMidGray := map[byte]bool{}
	for x := musicCoverRect.Min.X; x < musicCoverRect.Max.X; x++ {
		r := ranks[musicCoverRect.Min.Y*c1device.DisplayWidth+x]
		if r > 31 {
			t.Fatalf("rank out of range: %d", r)
		}
		if r > 0 && r < 31 {
			seenMidGray[r] = true
		}
	}
	if len(seenMidGray) < 20 {
		t.Fatalf("expected rich 32-gray cover levels, got only %d mid-gray levels", len(seenMidGray))
	}
	// Verify white outer margins and white footer gap stay clean.
	for y := 0; y < c1device.DisplayHeight; y++ {
		for _, x := range []int{0, 1, 294, 295} {
			if ranks[y*c1device.DisplayWidth+x] != 0 {
				t.Fatalf("margin pixel non-white at %d,%d: rank=%d", x, y, ranks[y*c1device.DisplayWidth+x])
			}
		}
	}
	for y := 126; y < 128; y++ {
		for x := 0; x < c1device.DisplayWidth; x++ {
			if ranks[y*c1device.DisplayWidth+x] != 0 {
				t.Fatalf("footer gap non-white at %d,%d: rank=%d", x, y, ranks[y*c1device.DisplayWidth+x])
			}
		}
	}
}

func TestMusicDisplayPartialRegionUpdatePreservesCover(t *testing.T) {
	face, small := uiTestFaces(t)
	plat := &fakeBWPlatform{}
	sess := &fakeEPDSession{}
	disp := newMusicDisplay(plat, sess)
	if !disp.SupportsGray32() {
		t.Fatal("expected gray32 support with EPD session")
	}

	state := appState{
		tracks:        []Track{{Title: "夏日的风", Path: "summer.mp3"}},
		current:       0,
		selected:      0,
		playing:       true,
		position:      10 * time.Second,
		duration:      200 * time.Second,
		volume:        50,
		graySupported: true,
		grayMode:      true,
	}
	first := renderMusicGray32(state, face, small)
	if err := disp.DrawGray32(first, true); err != nil {
		t.Fatal(err)
	}
	if len(sess.grayCalls) != 1 || sess.grayCalls[0].Clear != c1device.GrayClearNative || sess.grayCalls[0].Region != nil {
		t.Fatalf("unexpected initial gray32 call: %+v", sess.grayCalls)
	}

	// Identical frame must skip refresh completely.
	if err := disp.DrawGray32(first, false); err != nil {
		t.Fatal(err)
	}
	if len(sess.grayCalls) != 1 {
		t.Fatalf("duplicate frame should not redraw, got %d calls", len(sess.grayCalls))
	}

	// Progress update should use fast partial region that does not overlap album artwork.
	state.position = 25 * time.Second
	second := renderMusicGray32(state, face, small)
	if err := disp.DrawGray32(second, false); err != nil {
		t.Fatal(err)
	}
	if len(sess.grayCalls) != 2 {
		t.Fatalf("expected 2 gray32 calls, got %d", len(sess.grayCalls))
	}
	call := sess.grayCalls[1]
	if call.Clear != c1device.GrayClearFastWhite || call.Region == nil {
		t.Fatalf("expected partial fast-white update, got %+v", call)
	}
	if call.Region.Overlaps(musicCoverRect) {
		t.Fatalf("progress update region %v should not touch album cover %v", *call.Region, musicCoverRect)
	}

	// Switching to animated BW uses EPDSession.DrawFastBW; returning to Gray32 uses native clear.
	bw := renderMusic(state, face, small)
	if err := disp.DrawBW(bw, false); err != nil {
		t.Fatal(err)
	}
	if len(sess.bwCalls) != 1 || !sess.bwCalls[0] {
		t.Fatalf("expected initial fast BW with forceWhite=true, got %+v", sess.bwCalls)
	}
	if err := disp.DrawGray32(second, false); err != nil {
		t.Fatal(err)
	}
	if len(sess.grayCalls) != 3 || sess.grayCalls[2].Clear != c1device.GrayClearNative {
		t.Fatalf("expected native clear returning from BW to gray32, got %+v", sess.grayCalls[2])
	}
}

func TestMusicDisplayFallbackOnSessionFailure(t *testing.T) {
	plat := &fakeBWPlatform{}
	sess := &fakeEPDSession{failGray: errors.New("epd busy")}
	disp := newMusicDisplay(plat, sess)
	var gray c1device.Gray32Frame
	if err := disp.DrawGray32(gray, true); err == nil {
		t.Fatal("expected gray32 failure to trigger caller BW fallback")
	}
	if !sess.closed {
		t.Fatal("failed session should be closed")
	}
	var bw c1device.Frame
	if err := disp.DrawBW(bw, false); err != nil {
		t.Fatal(err)
	}
	if len(plat.draws) != 1 || !plat.draws[0] {
		t.Fatalf("expected legacy platform full-refresh fallback, got %+v", plat.draws)
	}
}

func TestLoadFLACArtworkExtractsAndCachesPicture(t *testing.T) {
	dir := t.TempDir()
	trackPath := filepath.Join(dir, "sample.flac")

	artwork := image.NewGray(image.Rect(0, 0, 64, 64))
	for i := range artwork.Pix {
		artwork.Pix[i] = 132
	}
	var imgBuf bytes.Buffer
	if err := png.Encode(&imgBuf, artwork); err != nil {
		t.Fatal(err)
	}
	mime := []byte("image/png")
	var picBody bytes.Buffer
	_ = binary.Write(&picBody, binary.BigEndian, uint32(3)) // front cover
	_ = binary.Write(&picBody, binary.BigEndian, uint32(len(mime)))
	picBody.Write(mime)
	_ = binary.Write(&picBody, binary.BigEndian, uint32(0)) // desc len
	_ = binary.Write(&picBody, binary.BigEndian, uint32(64))
	_ = binary.Write(&picBody, binary.BigEndian, uint32(64))
	_ = binary.Write(&picBody, binary.BigEndian, uint32(8))
	_ = binary.Write(&picBody, binary.BigEndian, uint32(0))
	_ = binary.Write(&picBody, binary.BigEndian, uint32(imgBuf.Len()))
	picBody.Write(imgBuf.Bytes())

	var flac bytes.Buffer
	flac.WriteString("fLaC")
	bodyLen := picBody.Len()
	flac.Write([]byte{0x80 | 6, byte(bodyLen >> 16), byte(bodyLen >> 8), byte(bodyLen)})
	flac.Write(picBody.Bytes())
	if err := os.WriteFile(trackPath, flac.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	cover := requireGrayCover(t, loadTrackCover(trackPath))
	if isDefaultCover(cover) {
		t.Fatal("FLAC picture block was not decoded")
	}
	if cover.GrayAt(32, 32).Y != 132 {
		t.Fatalf("unexpected FLAC cover luminance=%d want 132", cover.GrayAt(32, 32).Y)
	}
	if _, err := os.Stat(artworkCachePath(trackPath)); err != nil {
		t.Fatalf("FLAC cover cache was not created: %v", err)
	}
}

func TestGrayToggleKeyAndPreferencePersistence(t *testing.T) {
	for _, r := range []rune{'g', 'G'} {
		if musicActionForEvent(c1device.Event{Key: c1device.KeyRune, Rune: r}) != actionToggleGray {
			t.Fatalf("rune %q should toggle gray32", r)
		}
		if musicActionForEvent(c1device.Event{Key: c1device.KeyRune, Rune: r, Repeat: true}) != actionNone {
			t.Fatalf("repeat rune %q should be ignored", r)
		}
	}
	path := filepath.Join(t.TempDir(), "music", "display.json")
	if err := saveDisplayPreferences(path, displayPreferences{Visual: visualStatic, GrayDisabled: true}); err != nil {
		t.Fatal(err)
	}
	got := loadDisplayPreferences(path)
	if got.Visual != visualStatic || !got.GrayDisabled {
		t.Fatalf("unexpected preferences: %+v", got)
	}
}
