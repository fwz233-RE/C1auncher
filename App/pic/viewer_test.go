package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"c1device"
)

func TestRawFrameRoundTrip(t *testing.T) {
	var frame c1device.Frame
	for i := range frame {
		frame[i] = byte(i*73 + 19)
	}
	path := filepath.Join(t.TempDir(), "wallpaper.raw")
	if err := os.WriteFile(path, frame[:], 0644); err != nil {
		t.Fatal(err)
	}
	picture, err := loadPicture(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := renderImmersive(picture); got != frame {
		t.Fatal("RAW bit order/orientation changed")
	}
	if err := os.WriteFile(path, frame[:len(frame)-1], 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPicture(path); err == nil {
		t.Fatal("truncated RAW accepted")
	}
}

func TestPictureRootsIncludeRawAndDeduplicate(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"Pic", "Pictures/album"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{
		"Pic/wallpaper.raw",
		"Pic/wallpaper.gray32",
		"Pictures/WALLPAPER.GRAY32",
		"Pictures/album/photo.JPG",
		"Pictures/transparent.PNG",
		"Pictures/ignore.txt",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("fixture"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	pictures, err := scanPictureRoots([]string{filepath.Join(root, "Pic"), filepath.Join(root, "Pic"), filepath.Join(root, "missing"), filepath.Join(root, "Pictures")})
	if err != nil {
		t.Fatal(err)
	}
	if len(pictures) != 3 {
		t.Fatalf("got %d pictures: %v", len(pictures), pictures)
	}
	for _, p := range pictures {
		if filepath.Base(p.Path) == wallpaperGray32FileName || filepath.Base(p.Name) == wallpaperGray32FileName {
			t.Fatalf("wallpaper.gray32 should not appear in library: %v", p)
		}
	}
}

func TestDeleteProtectionRejectsWallpaperGray32(t *testing.T) {
	dir := t.TempDir()
	grayPath := filepath.Join(dir, wallpaperGray32FileName)
	if err := os.WriteFile(grayPath, bytes.Repeat([]byte{1}, gray32WallpaperBytes), 0644); err != nil {
		t.Fatal(err)
	}
	if err := deletePicture(Picture{Path: grayPath, Name: wallpaperGray32FileName}); err == nil {
		t.Fatal("deletePicture allowed deleting wallpaper.gray32")
	}
	state := pictureState{
		pictures:    []Picture{{Path: grayPath, Name: wallpaperGray32FileName}},
		selected:    0,
		current:     image.NewGray(image.Rect(0, 0, 10, 10)),
		picturesDir: dir,
	}
	state.handle(c1device.Event{Key: c1device.KeyRune, Rune: 'd'})
	state.handle(c1device.Event{Key: c1device.KeyOK})
	if _, err := os.Lstat(grayPath); err != nil {
		t.Fatalf("UI delete removed wallpaper.gray32: %v", err)
	}
	if state.notice != "当前壁纸不能在这里删除" {
		t.Fatalf("unexpected notice = %q", state.notice)
	}
}

func TestUnreadableRootDoesNotHideOtherPictures(t *testing.T) {
	root := t.TempDir()
	bad := filepath.Join(root, "not-directory")
	if err := os.WriteFile(bad, []byte("file"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "good.png"), []byte("fixture"), 0644); err != nil {
		t.Fatal(err)
	}
	pictures, err := scanPictureRoots([]string{bad, root})
	if err == nil || len(pictures) != 1 {
		t.Fatalf("pictures=%v err=%v", pictures, err)
	}
}

func TestWallpaperRequiresExplicitConfirmationAndMatchesImmersive(t *testing.T) {
	dir := t.TempDir()
	old := bytes.Repeat([]byte{0x55}, c1device.FrameBytes)
	path := filepath.Join(dir, wallpaperFileName)
	grayPath := filepath.Join(dir, wallpaperGray32FileName)
	if err := os.WriteFile(path, old, 0644); err != nil {
		t.Fatal(err)
	}
	picture := image.NewGray(image.Rect(0, 0, 200, 100))
	state := pictureState{current: picture, picturesDir: dir, immersive: true}
	state.handle(c1device.Event{Key: c1device.KeyPause})
	if !state.confirmWallpaper {
		t.Fatal("P did not prompt")
	}
	got, _ := os.ReadFile(path)
	if !bytes.Equal(got, old) {
		t.Fatal("P overwrote without confirmation")
	}
	if _, err := os.Lstat(grayPath); !os.IsNotExist(err) {
		t.Fatal("P created wallpaper.gray32 without confirmation")
	}
	state.handle(c1device.Event{Key: c1device.KeyBack})
	if state.confirmWallpaper || !state.immersive {
		t.Fatal("cancel left viewing mode")
	}
	state.handle(c1device.Event{Key: c1device.KeyPause})
	state.handle(c1device.Event{Key: c1device.KeyOK, Repeat: true})
	got, _ = os.ReadFile(path)
	if !bytes.Equal(got, old) {
		t.Fatal("repeated OK confirmed wallpaper")
	}
	if _, err := os.Lstat(grayPath); !os.IsNotExist(err) {
		t.Fatal("repeated OK created wallpaper.gray32")
	}
	state.handle(c1device.Event{Key: c1device.KeyOK})
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := renderImmersive(picture)
	if !bytes.Equal(got, want[:]) {
		t.Fatal("saved wallpaper differs from clean full-screen frame")
	}
	grayGot, err := os.ReadFile(grayPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(grayGot) != gray32WallpaperBytes {
		t.Fatalf("saved wallpaper.gray32 length = %d, want %d", len(grayGot), gray32WallpaperBytes)
	}
	assertNoWallpaperTempFiles(t, dir)
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("unexpected files in wallpaper dir: %d", len(entries))
	}
}

func TestMultiGrayPNGWallpaperSavesRawAndGray32(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "gradient.png")
	src := image.NewGray(image.Rect(0, 0, c1device.DisplayWidth, c1device.DisplayHeight))
	for y := 0; y < c1device.DisplayHeight; y++ {
		for x := 0; x < c1device.DisplayWidth; x++ {
			src.SetGray(x, y, color.Gray{Y: uint8(x * 255 / (c1device.DisplayWidth - 1))})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pngPath, buf.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}

	state := pictureState{
		pictures:    []Picture{{Path: pngPath, Name: "gradient.png"}},
		selected:    0,
		picturesDir: dir,
	}
	state.loadSelected()
	if state.current == nil {
		t.Fatal("failed to load gradient.png")
	}

	// Execute P -> OK to set wallpaper.
	state.handle(c1device.Event{Key: c1device.KeyPause})
	if !state.confirmWallpaper {
		t.Fatal("P did not open wallpaper confirmation")
	}
	state.handle(c1device.Event{Key: c1device.KeyOK})

	rawBytes, err := os.ReadFile(filepath.Join(dir, wallpaperFileName))
	if err != nil {
		t.Fatalf("read wallpaper.raw: %v", err)
	}
	if len(rawBytes) != 5624 {
		t.Fatalf("wallpaper.raw length = %d, want 5624", len(rawBytes))
	}
	wantRaw := renderImmersive(state.current)
	if !bytes.Equal(rawBytes, wantRaw[:]) {
		t.Fatal("wallpaper.raw does not match renderImmersive")
	}

	grayBytes, err := os.ReadFile(filepath.Join(dir, wallpaperGray32FileName))
	if err != nil {
		t.Fatalf("read wallpaper.gray32: %v", err)
	}
	if len(grayBytes) != 45032 {
		t.Fatalf("wallpaper.gray32 length = %d, want 45032", len(grayBytes))
	}
	if string(grayBytes[0:6]) != "C1GW01" {
		t.Fatalf("magic = %q, want C1GW01", string(grayBytes[0:6]))
	}
	if grayBytes[6] != 0x01 || grayBytes[7] != 0x00 || binary.LittleEndian.Uint16(grayBytes[6:8]) != 1 {
		t.Fatalf("version = %x, want 0100 (1)", grayBytes[6:8])
	}
	rawDigest := sha256.Sum256(rawBytes)
	if !bytes.Equal(grayBytes[8:40], rawDigest[:]) {
		t.Fatalf("header sha256 = %x, want %x", grayBytes[8:40], rawDigest)
	}

	levels := make(map[byte]bool)
	for i, px := range grayBytes[40:] {
		if px > 31 {
			t.Fatalf("pixel %d = %d exceeds 31", i, px)
		}
		levels[px] = true
	}
	if len(levels) < 16 {
		t.Fatalf("expected multi-level grayscale image, only found %d levels", len(levels))
	}
	wantGray := renderImmersiveGray32(state.current)
	if !bytes.Equal(grayBytes[40:], wantGray[:]) {
		t.Fatal("wallpaper.gray32 pixels differ from renderImmersiveGray32")
	}
	assertNoWallpaperTempFiles(t, dir)
}

func TestRawWallpaperSavesRawAndRemovesStaleGray32(t *testing.T) {
	dir := t.TempDir()
	oldRaw := bytes.Repeat([]byte{0x11}, c1device.FrameBytes)
	if err := os.WriteFile(filepath.Join(dir, wallpaperFileName), oldRaw, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, wallpaperGray32FileName), bytes.Repeat([]byte{0x07}, gray32WallpaperBytes), 0644); err != nil {
		t.Fatal(err)
	}

	var newFrame c1device.Frame
	for i := range newFrame {
		newFrame[i] = byte(i*53 + 9)
	}
	sampleRawPath := filepath.Join(dir, "sample.raw")
	if err := os.WriteFile(sampleRawPath, newFrame[:], 0644); err != nil {
		t.Fatal(err)
	}

	state := pictureState{
		pictures:    []Picture{{Path: sampleRawPath, Name: "sample.raw"}},
		selected:    0,
		picturesDir: dir,
	}
	state.loadSelected()
	if state.current == nil {
		t.Fatal("failed to load sample.raw")
	}

	state.handle(c1device.Event{Key: c1device.KeyPause})
	state.handle(c1device.Event{Key: c1device.KeyOK})

	gotRaw, err := os.ReadFile(filepath.Join(dir, wallpaperFileName))
	if err != nil {
		t.Fatalf("read wallpaper.raw: %v", err)
	}
	if !bytes.Equal(gotRaw, newFrame[:]) {
		t.Fatal("wallpaper.raw was not updated from sample.raw")
	}
	if _, err := os.Lstat(filepath.Join(dir, wallpaperGray32FileName)); !os.IsNotExist(err) {
		t.Fatalf("stale wallpaper.gray32 should be removed when setting a .raw wallpaper, err=%v", err)
	}
	assertNoWallpaperTempFiles(t, dir)
}

func TestWallpaperFailureAndLoadingDoNotOverwrite(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "wallpaper.raw"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := saveWallpaper(dir, c1device.Frame{}); err == nil {
		t.Fatal("directory target accepted")
	}
	state := pictureState{loading: true, current: image.NewGray(image.Rect(0, 0, 10, 10)), picturesDir: dir}
	state.handle(c1device.Event{Key: c1device.KeyPause})
	if state.confirmWallpaper {
		t.Fatal("loading image can be saved")
	}
}

func TestNavigationAndBackFromImmersive(t *testing.T) {
	state := pictureState{pictures: []Picture{{Path: "first"}, {Path: "second"}}, selected: 0, current: image.NewGray(image.Rect(0, 0, 10, 10))}
	state.handle(c1device.Event{Key: c1device.KeyOK})
	if !state.immersive {
		t.Fatal("OK did not enter full screen")
	}
	_, quit := state.handle(c1device.Event{Key: c1device.KeyBack})
	if quit || state.immersive {
		t.Fatal("back did not leave full screen first")
	}
	state.handle(c1device.Event{Key: c1device.KeyRight})
	if state.selected != 1 || !state.loadRequested || !state.loading || state.current != nil {
		t.Fatal("right did not request next image")
	}
	state.handle(c1device.Event{Key: c1device.KeyLeft})
	if state.selected != 0 {
		t.Fatal("left did not request previous image")
	}
}

func TestLoaderCancelsWithoutParallelDecodes(t *testing.T) {
	var active atomic.Int32
	var peak atomic.Int32
	started := make(chan string, 64)
	decode := func(ctx context.Context, path string) (image.Image, error) {
		n := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
		}
		started <- path
		if path != "last" {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return image.NewGray(image.Rect(0, 0, 1, 1)), nil
	}
	loader := newPictureLoader(context.Background(), decode)
	defer loader.close()
	loader.selectPath("first")
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("decode not started")
	}
	for i := 0; i < 20; i++ {
		loader.selectPath("superseded")
	}
	last := loader.selectPath("last")
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		select {
		case result := <-loader.results:
			if result.generation != last {
				continue
			}
			if result.err != nil || result.picture == nil {
				t.Fatalf("latest request failed: %v", result.err)
			}
			if peak.Load() != 1 {
				t.Fatalf("parallel decodes=%d", peak.Load())
			}
			return
		case <-started:
		case <-timer.C:
			t.Fatal("latest request did not finish")
		}
	}
}

func TestCancelledPictureLoad(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := loadPictureContext(ctx, "nonexistent.png")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestExtremeAspectRatioRetainsOnePixel(t *testing.T) {
	for _, source := range []image.Rectangle{image.Rect(0, 0, 16000, 1), image.Rect(0, 0, 1, 16000)} {
		got := fitImageRect(source, image.Rect(0, 0, 296, 152))
		if got.Empty() || got.Dx() > 296 || got.Dy() > 152 {
			t.Fatalf("bad fit %v", got)
		}
	}
}

func TestGray32ToggleAndFallback(t *testing.T) {
	picture := image.NewGray(image.Rect(0, 0, 296, 152))
	state := pictureState{current: picture, immersive: true, graySupported: true, grayMode: true}
	if !state.shouldDrawGray32() {
		t.Fatal("expected gray32 active in clean immersive mode")
	}
	state.handle(c1device.Event{Key: c1device.KeyRune, Rune: 'g'})
	if state.grayMode || state.shouldDrawGray32() {
		t.Fatal("g did not switch to BW mode")
	}
	state.notice = ""
	state.handle(c1device.Event{Key: c1device.KeyRune, Rune: 'G'})
	if !state.grayMode {
		t.Fatal("G did not switch back to gray32 mode")
	}
	// Notice overlay forces BW until notice clears.
	if state.shouldDrawGray32() {
		t.Fatal("expected BW draw while notice is visible")
	}
	state.notice = ""
	if !state.shouldDrawGray32() {
		t.Fatal("expected gray32 once notice clears")
	}
	// Unsupported core stays BW and informs user.
	legacy := pictureState{current: picture, immersive: true, graySupported: false}
	legacy.handle(c1device.Event{Key: c1device.KeyRune, Rune: 'g'})
	if legacy.grayMode || legacy.notice == "" {
		t.Fatal("legacy core should keep BW and show upgrade notice")
	}
	ranks := renderImmersiveGray32(picture)
	if ranks[0] != 31 {
		t.Fatalf("black image pixel rank=%d want 31", ranks[0])
	}
}
