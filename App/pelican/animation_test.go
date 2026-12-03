package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"c1device"
)

func TestFrames(t *testing.T) {
	grayFrames := animationGray32Frames()
	bwFrames := animationFrames()
	seenGray := map[c1device.Gray32Frame]bool{}
	seenBW := map[c1device.Frame]bool{}
	ranksUsed := map[byte]bool{}

	for i := 0; i < frameCount; i++ {
		gf := grayFrames[i]
		if seenGray[gf] {
			t.Fatalf("duplicate gray32 frame %d", i)
		}
		seenGray[gf] = true

		bf := bwFrames[i]
		if seenBW[bf] {
			t.Fatalf("duplicate 1-bit frame %d", i)
		}
		seenBW[bf] = true

		if gf != packGray32(render(i+frameCount)) {
			t.Fatalf("gray32 loop not periodic at frame %d", i)
		}
		if bf != pack(render(i+frameCount)) {
			t.Fatalf("1-bit loop not periodic at frame %d", i)
		}

		img := render(i)
		if img.Bounds() != image.Rect(0, 0, c1device.DisplayWidth, c1device.DisplayHeight) {
			t.Fatal("dimensions mismatch")
		}

		inkPixels := 0
		shadedPixels := 0
		for _, r := range gf {
			if r > 31 {
				t.Fatalf("gray32 pixel out of range 0..31: got %d at frame %d", r, i)
			}
			ranksUsed[r] = true
			if r > 0 {
				shadedPixels++
			}
			if r >= 16 {
				inkPixels++
			}
		}
		if inkPixels < 1500 || inkPixels > 18000 {
			t.Fatalf("unexpected dark ink coverage %d at frame %d", inkPixels, i)
		}
		if shadedPixels <= inkPixels+500 {
			t.Fatalf("expected visible soft grayscale shading beyond 1-bit ink (shaded=%d, ink=%d)", shadedPixels, inkPixels)
		}
	}

	if len(ranksUsed) < 10 {
		t.Fatalf("expected rich 32-level grayscale tones, got only %d distinct ranks", len(ranksUsed))
	}
	if !ranksUsed[0] || !ranksUsed[31] {
		t.Fatalf("expected both pure white (0) and pure black (31) ranks")
	}
}

func TestPacking(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, c1device.DisplayWidth, c1device.DisplayHeight))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	for _, p := range []image.Point{{0, 0}, {0, 7}, {295, 8}, {295, 151}} {
		img.SetGray(p.X, p.Y, color.Gray{Y: 0})
	}
	f := pack(img)
	if len(f) != c1device.FrameBytes || f[0] != 0x81 || f[591] != 0x80 || f[5623] != 0x01 {
		t.Fatal("incorrect vertical packing")
	}

	img.SetGray(10, 2, color.Gray{Y: 128})
	gf := packGray32(img)
	if len(gf) != c1device.Gray32Bytes {
		t.Fatalf("unexpected gray32 length %d", len(gf))
	}
	if gf[0] != 31 || gf[7*c1device.DisplayWidth+0] != 31 || gf[8*c1device.DisplayWidth+295] != 31 || gf[151*c1device.DisplayWidth+295] != 31 {
		t.Fatal("incorrect row-major black gray32 packing")
	}
	if gf[1] != 0 {
		t.Fatalf("expected white pixel rank 0, got %d", gf[1])
	}
	mid := gf[2*c1device.DisplayWidth+10]
	if mid < 14 || mid > 17 {
		t.Fatalf("expected mid-gray rank near 15..16 for Y=128, got %d", mid)
	}
	for y := 0; y <= 255; y++ {
		if r := grayToRank(uint8(y)); r > 31 {
			t.Fatalf("grayToRank(%d) out of range: %d", y, r)
		}
	}
}

func TestPreviewAndCLI(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pelican.gif")
	var out bytes.Buffer
	if err := run([]string{"--preview", path}, &out); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	g, err := gif.DecodeAll(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Image) != frameCount || g.LoopCount != 0 || g.Delay[0] != 3 || g.Config.Width != 888 || g.Config.Height != 456 {
		t.Fatalf("invalid default preview: frames=%d loop=%d delay=%d size=%dx%d", len(g.Image), g.LoopCount, g.Delay[0], g.Config.Width, g.Config.Height)
	}
	if len(g.Image[0].Palette) < 16 {
		t.Fatalf("expected grayscale palette in preview GIF, got %d colors", len(g.Image[0].Palette))
	}
	usedIdx := map[uint8]bool{}
	for _, px := range g.Image[0].Pix {
		usedIdx[px] = true
	}
	if len(usedIdx) < 8 {
		t.Fatalf("expected multiple gray tones in preview frame, got %d indices", len(usedIdx))
	}

	pathSlow := filepath.Join(t.TempDir(), "pelican-slow.gif")
	if err := run([]string{"--preview", pathSlow, "--interval", "750ms"}, &out); err != nil {
		t.Fatal(err)
	}
	fSlow, err := os.Open(pathSlow)
	if err != nil {
		t.Fatal(err)
	}
	defer fSlow.Close()
	gSlow, err := gif.DecodeAll(fSlow)
	if err != nil {
		t.Fatal(err)
	}
	if gSlow.Delay[0] != 75 {
		t.Fatalf("expected delay 75 for 750ms interval, got %d", gSlow.Delay[0])
	}

	if err := run([]string{"--version"}, &out); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out.Bytes(), []byte("pelican ")) {
		t.Fatal("version missing")
	}
	if err := run([]string{"--interval", "0ms"}, &out); err == nil {
		t.Fatal("accepted zero interval")
	}
	if err := run([]string{"--interval", "10ms"}, &out); err == nil {
		t.Fatal("accepted sub-minimum interval")
	}
	if err := run([]string{"--interval", "10s"}, &out); err == nil {
		t.Fatal("accepted excessive interval")
	}
}

type fakePlatform struct {
	events chan c1device.Event
	calls  chan bool
	err    error
}

func (p *fakePlatform) Draw(_ c1device.Frame, full bool) error { p.calls <- full; return p.err }
func (p *fakePlatform) Events() <-chan c1device.Event          { return p.events }
func (p *fakePlatform) Close() error                           { return nil }

type fakeGray32Platform struct {
	*fakePlatform
	supported bool
}

func (p *fakeGray32Platform) SupportsGray32() bool { return p.supported }
func (p *fakeGray32Platform) DrawGray32(_ c1device.Gray32Frame, _ c1device.GrayOptions) error {
	return nil
}

type fakeEPDSession struct {
	mu              sync.Mutex
	respPath        string
	ops             []string
	beginNativeArgs []bool
	staticOpts      []c1device.GrayOptions
	fastBWInitArgs  []bool
	dynFrames       []c1device.Gray32Frame
	dynDelays       []uint32
	beginErr        error
	dynFrameErr     error
	fastBWErr       error
	dynFrameCh      chan int
	staticCh        chan c1device.GrayOptions
	fastBWCh        chan bool
	closed          bool
}

func newFakeEPDSession(respPath string) *fakeEPDSession {
	return &fakeEPDSession{
		respPath:   respPath,
		dynFrameCh: make(chan int, 128),
		staticCh:   make(chan c1device.GrayOptions, 16),
		fastBWCh:   make(chan bool, 64),
	}
}

func (s *fakeEPDSession) DrawStaticGray32(_ c1device.Gray32Frame, opts c1device.GrayOptions) error {
	s.mu.Lock()
	s.ops = append(s.ops, "static_gray32")
	s.staticOpts = append(s.staticOpts, opts)
	s.mu.Unlock()
	select {
	case s.staticCh <- opts:
	default:
	}
	return nil
}

func (s *fakeEPDSession) DrawFastBW(_ c1device.Frame, forceInitialWhite bool) error {
	s.mu.Lock()
	s.ops = append(s.ops, "fast_bw")
	s.fastBWInitArgs = append(s.fastBWInitArgs, forceInitialWhite)
	err := s.fastBWErr
	s.mu.Unlock()
	select {
	case s.fastBWCh <- forceInitialWhite:
	default:
	}
	return err
}

func (s *fakeEPDSession) BeginDynamic(nativeClear bool) error {
	s.mu.Lock()
	s.ops = append(s.ops, "begin_dyn")
	s.beginNativeArgs = append(s.beginNativeArgs, nativeClear)
	err := s.beginErr
	s.mu.Unlock()
	return err
}

func (s *fakeEPDSession) DrawDynamicFrame(f c1device.Gray32Frame, targetDelayUs uint32) error {
	s.mu.Lock()
	s.ops = append(s.ops, "dyn_frame")
	s.dynFrames = append(s.dynFrames, f)
	s.dynDelays = append(s.dynDelays, targetDelayUs)
	n := len(s.dynFrames)
	err := s.dynFrameErr
	s.mu.Unlock()
	select {
	case s.dynFrameCh <- n:
	default:
	}
	time.Sleep(time.Millisecond)
	return err
}

func (s *fakeEPDSession) EndDynamic() error {
	s.mu.Lock()
	s.ops = append(s.ops, "end_dyn")
	s.mu.Unlock()
	return nil
}

func (s *fakeEPDSession) Close() error {
	s.mu.Lock()
	s.ops = append(s.ops, "close")
	s.closed = true
	s.mu.Unlock()
	return nil
}

func (s *fakeEPDSession) snapshotOps() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.ops))
	copy(out, s.ops)
	return out
}

func TestDynamicPlaybackPauseResumeAndCleanup(t *testing.T) {
	base := &fakePlatform{events: make(chan c1device.Event, 8), calls: make(chan bool, 4)}
	plat := &fakeGray32Platform{fakePlatform: base, supported: true}
	sess := newFakeEPDSession("")

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- runPlayback(
			ctx,
			plat,
			false,
			0,
			func(resp string) (epdSession, error) {
				if resp != "" {
					t.Errorf("expected empty response table path on 2.10.1+ first attempt, got %q", resp)
				}
				return sess, nil
			},
			func() string { return "" },
			func() string { return "" },
		)
	}()

	// Wait for at least 3 dynamic frames.
	for i := 0; i < 3; i++ {
		select {
		case <-sess.dynFrameCh:
		case <-ctx.Done():
			t.Fatal("dynamic playback stalled")
		}
	}

	// Pause with OK -> should EndDynamic() and draw static 32-gray freeze with GrayClearFastWhite.
	base.events <- c1device.Event{Key: c1device.KeyOK}
	select {
	case opts := <-sess.staticCh:
		if opts.Clear != c1device.GrayClearFastWhite {
			t.Fatalf("expected GrayClearFastWhite on pause, got %v", opts.Clear)
		}
	case <-ctx.Done():
		t.Fatal("pause static freeze did not occur")
	}

	// Drain any buffered frame notifications and ensure no frames advance while paused.
	time.Sleep(15 * time.Millisecond)
	sess.mu.Lock()
	countWhilePaused := len(sess.dynFrames)
	sess.mu.Unlock()
	time.Sleep(15 * time.Millisecond)
	sess.mu.Lock()
	countAfterWait := len(sess.dynFrames)
	sess.mu.Unlock()
	if countAfterWait != countWhilePaused {
		t.Fatalf("dynamic frames advanced while paused: %d -> %d", countWhilePaused, countAfterWait)
	}

	// Resume with Space -> should call BeginDynamic(false) and stream more frames.
	base.events <- c1device.Event{Key: c1device.KeyRune, Rune: ' '}
	resumed := false
	deadline := time.After(time.Second)
	for !resumed {
		select {
		case n := <-sess.dynFrameCh:
			if n > countAfterWait {
				resumed = true
			}
		case <-deadline:
			t.Fatal("resume did not produce new dynamic frames")
		}
	}

	// Exit with Back -> must EndDynamic() before Close().
	base.events <- c1device.Event{Key: c1device.KeyBack}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("unexpected playback error: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("dynamic exit stalled")
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()
	if !sess.closed {
		t.Fatal("session was not closed on exit")
	}
	if len(sess.beginNativeArgs) != 2 || !sess.beginNativeArgs[0] || sess.beginNativeArgs[1] {
		t.Fatalf("expected BeginDynamic(true) then BeginDynamic(false), got %v", sess.beginNativeArgs)
	}
	for i, d := range sess.dynDelays {
		if d != 0 {
			t.Fatalf("expected targetDelayUs=0 at frame %d, got %d", i, d)
		}
	}
	// Verify final two ops are end_dyn followed by close.
	if len(sess.ops) < 2 || sess.ops[len(sess.ops)-2] != "end_dyn" || sess.ops[len(sess.ops)-1] != "close" {
		t.Fatalf("expected final ops [end_dyn close], got %v", sess.ops)
	}
}

func TestBackendSelectionAndFallbacks(t *testing.T) {
	t.Run("2.10.0 response table fallback", func(t *testing.T) {
		base := &fakePlatform{events: make(chan c1device.Event, 1), calls: make(chan bool, 1)}
		plat := &fakeGray32Platform{fakePlatform: base, supported: true}
		first := newFakeEPDSession("")
		first.beginErr = errors.New("epd op 3 failed: -22")
		second := newFakeEPDSession("/storage/c1/share/c1epd/pixel_response.bin")

		var opened []string
		sel := selectBackend(
			plat,
			false,
			0,
			func(resp string) (epdSession, error) {
				opened = append(opened, resp)
				if resp == "" {
					return first, nil
				}
				return second, nil
			},
			func() string { return "" },
			func() string { return "/storage/c1/share/c1epd/pixel_response.bin" },
		)
		if sel.mode != modeDynamicGray32 || !sel.dynamicBegun || sel.session != second {
			t.Fatalf("expected dynamic mode via 2.10.0 fallback, got mode=%v begun=%v", sel.mode, sel.dynamicBegun)
		}
		if !first.closed {
			t.Fatal("expected initial session to be closed before reopening with response table")
		}
		if len(opened) != 2 || opened[0] != "" || opened[1] != "/storage/c1/share/c1epd/pixel_response.bin" {
			t.Fatalf("unexpected session open sequence: %v", opened)
		}
		_ = sel.session.Close()
	})

	t.Run("tier-2 fast bw fallback without response table", func(t *testing.T) {
		base := &fakePlatform{events: make(chan c1device.Event, 4), calls: make(chan bool, 4)}
		plat := &fakeGray32Platform{fakePlatform: base, supported: true}
		sess := newFakeEPDSession("")
		sess.beginErr = errors.New("no response table")

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			done <- runPlayback(
				ctx,
				plat,
				true,
				35*time.Millisecond,
				func(resp string) (epdSession, error) { return sess, nil },
				func() string { return "" },
				func() string { return "" },
			)
		}()

		for i := 0; i < 2; i++ {
			select {
			case initW := <-sess.fastBWCh:
				if initW != (i == 0) {
					t.Fatalf("fast bw frame %d: forceInitialWhite=%v, want %v", i, initW, i == 0)
				}
			case <-ctx.Done():
				t.Fatal("fast bw playback stalled")
			}
		}

		// Pause in Tier-2 FastBW should still render static 32-gray freeze.
		base.events <- c1device.Event{Key: c1device.KeyPause}
		select {
		case opts := <-sess.staticCh:
			if opts.Clear != c1device.GrayClearFastWhite {
				t.Fatalf("expected GrayClearFastWhite on fast-bw pause, got %v", opts.Clear)
			}
		case <-ctx.Done():
			t.Fatal("fast bw pause freeze stalled")
		}

		base.events <- c1device.Event{Key: c1device.KeyRune, Rune: 'q'}
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("fast bw exit error: %v", err)
			}
		case <-ctx.Done():
			t.Fatal("fast bw exit stalled")
		}
		if !sess.closed {
			t.Fatal("expected fast bw session closed on exit")
		}
	})

	t.Run("slow custom interval skips dynamic HV and uses fast bw", func(t *testing.T) {
		base := &fakePlatform{events: make(chan c1device.Event, 1), calls: make(chan bool, 1)}
		plat := &fakeGray32Platform{fakePlatform: base, supported: true}
		sess := newFakeEPDSession("")

		sel := selectBackend(
			plat,
			true,
			500*time.Millisecond,
			func(resp string) (epdSession, error) { return sess, nil },
			func() string { return "" },
			func() string { return "" },
		)
		if sel.mode != modeFastBW || sel.dynamicBegun {
			t.Fatalf("expected fast bw for slow custom interval, got mode=%v", sel.mode)
		}
		if len(sess.snapshotOps()) != 0 {
			t.Fatalf("expected no BeginDynamic call for slow custom interval, got ops=%v", sess.snapshotOps())
		}
		_ = sel.session.Close()
	})

	t.Run("tier-3 legacy fallback when SupportsGray32 is false", func(t *testing.T) {
		base := &fakePlatform{events: make(chan c1device.Event, 1), calls: make(chan bool, 8)}
		plat := &fakeGray32Platform{fakePlatform: base, supported: false}
		openCalled := false

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			done <- runPlayback(
				ctx,
				plat,
				true,
				time.Millisecond,
				func(string) (epdSession, error) {
					openCalled = true
					return nil, errors.New("should not be called")
				},
				func() string { return "" },
				func() string { return "" },
			)
		}()

		for i := 0; i < 2; i++ {
			select {
			case full := <-base.calls:
				if full != (i == 0) {
					t.Fatalf("legacy draw %d full=%v, want %v", i, full, i == 0)
				}
			case <-ctx.Done():
				t.Fatal("legacy fallback stalled")
			}
		}
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("legacy fallback exit error: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("legacy fallback exit stalled")
		}
		if openCalled {
			t.Fatal("session should not be opened when SupportsGray32 is false")
		}
	})
}

func TestPlayback(t *testing.T) {
	p := &fakePlatform{events: make(chan c1device.Event, 4), calls: make(chan bool, 8)}
	frames := animationFrames()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- play(ctx, p, &frames, time.Millisecond) }()
	for i := 0; i < 3; i++ {
		select {
		case full := <-p.calls:
			if full != (i == 0) {
				t.Fatal("only first frame should request full refresh")
			}
		case <-ctx.Done():
			t.Fatal("playback stalled")
		}
	}

	// Pause and resume in legacy mode.
	p.events <- c1device.Event{Key: c1device.KeyOK}
	time.Sleep(15 * time.Millisecond)
	for len(p.calls) > 0 {
		<-p.calls
	}
	time.Sleep(15 * time.Millisecond)
	if len(p.calls) != 0 {
		t.Fatal("legacy playback advanced while paused")
	}
	p.events <- c1device.Event{Key: c1device.KeyOK}
	select {
	case full := <-p.calls:
		if full {
			t.Fatal("resumed legacy frame should not force full refresh")
		}
	case <-ctx.Done():
		t.Fatal("legacy resume stalled")
	}

	p.events <- c1device.Event{Key: c1device.KeyBack}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("exit stalled")
	}
}

func TestDrawError(t *testing.T) {
	want := errors.New("screen failed")
	p := &fakePlatform{events: make(chan c1device.Event), calls: make(chan bool, 1), err: want}
	var frames [frameCount]c1device.Frame
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := play(ctx, p, &frames, time.Millisecond); !errors.Is(err, want) {
		t.Fatalf("lost draw error: %v", err)
	}
}
