package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestBackendKeySwitchingAndClamping(t *testing.T) {
	// 1) Old core (epdSupported=false): pressing B must stay in KERNEL with EPD N/A.
	oldCore := state{interval: 700 * time.Millisecond, epdSupported: false}
	if got := oldCore.key(48); got != showNotice {
		t.Fatalf("expected showNotice on old core B, got %v", got)
	}
	if oldCore.backend != backendKernel || oldCore.notice != "EPD N/A" {
		t.Fatalf("unexpected old core state: %+v", oldCore)
	}
	// U/I (50ms/33ms) clamp to 100ms in KERNEL.
	if got := oldCore.key(22); got != newSegment || oldCore.interval != 100*time.Millisecond {
		t.Fatalf("U in KERNEL should clamp to 100ms: action=%v interval=%v", got, oldCore.interval)
	}
	if got := oldCore.key(23); got != noAction || oldCore.interval != 100*time.Millisecond {
		t.Fatalf("I in KERNEL at 100ms should be noAction: action=%v interval=%v", got, oldCore.interval)
	}
	// G in KERNEL is ignored.
	if got := oldCore.key(34); got != noAction {
		t.Fatalf("G in KERNEL should be noAction, got %v", got)
	}

	// 2) EPD-capable core (epdSupported=true): B cycles KERNEL -> FAST_BW -> GRAY32 -> DYN32 -> KERNEL.
	s := state{interval: 700 * time.Millisecond, epdSupported: true}
	if got := s.key(48); got != newSegment || s.backend != backendFastBW {
		t.Fatalf("expected FAST_BW, got action=%v backend=%v", got, s.backend)
	}
	// FAST_BW supports U=50ms and I=33ms.
	if got := s.key(22); got != newSegment || s.interval != 50*time.Millisecond {
		t.Fatalf("U in FAST_BW expected 50ms: action=%v interval=%v", got, s.interval)
	}
	if got := s.key(23); got != newSegment || s.interval != 33*time.Millisecond {
		t.Fatalf("I in FAST_BW expected 33ms: action=%v interval=%v", got, s.interval)
	}
	// Right/+ at 33ms stays clamped; Left/- steps 33 -> 50 -> 100 -> 150.
	if got := s.key(106); got != noAction || s.interval != 33*time.Millisecond {
		t.Fatalf("faster at 33ms should clamp: %v %v", got, s.interval)
	}
	if got := s.key(105); got != newSegment || s.interval != 50*time.Millisecond {
		t.Fatalf("slower from 33ms expected 50ms: %v %v", got, s.interval)
	}
	if got := s.key(105); got != newSegment || s.interval != 100*time.Millisecond {
		t.Fatalf("slower from 50ms expected 100ms: %v %v", got, s.interval)
	}

	// Switch to GRAY32: interval stays >= 100ms; G toggles FAST/NATIVE clear.
	s.interval = 33 * time.Millisecond
	if got := s.key(48); got != newSegment || s.backend != backendGray32 || s.interval != 100*time.Millisecond {
		t.Fatalf("expected GRAY32 clamped to 100ms, got %v %v %v", got, s.backend, s.interval)
	}
	if s.grayClearMode() != grayClearFastWhite {
		t.Fatalf("expected default GRAY32 clear FAST, got %v", s.grayClearMode())
	}
	if got := s.key(34); got != newSegment || s.grayClearMode() != grayClearNative {
		t.Fatalf("G should toggle GRAY32 clear to NATIVE, got %v %v", got, s.grayClearMode())
	}
	if got := s.key(34); got != newSegment || s.grayClearMode() != grayClearFastWhite {
		t.Fatalf("G should toggle GRAY32 clear back to FAST, got %v %v", got, s.grayClearMode())
	}

	// Switch to DYN32: auto-selects 33ms (30fps) and caps max at 1000ms.
	s.interval = 700 * time.Millisecond
	if got := s.key(48); got != newSegment || s.backend != backendDyn32 || s.interval != 33*time.Millisecond {
		t.Fatalf("expected DYN32 at 33ms, got %v %v %v", got, s.backend, s.interval)
	}
	for i := 0; i < 40; i++ {
		s.key(105)
	}
	if s.interval != time.Second {
		t.Fatalf("DYN32 max interval should clamp to 1s, got %v", s.interval)
	}

	// Cycle back to KERNEL: restores saved interval (700ms).
	if got := s.key(48); got != newSegment || s.backend != backendKernel || s.interval != 700*time.Millisecond {
		t.Fatalf("expected return to KERNEL at 700ms, got %v %v %v", got, s.backend, s.interval)
	}

	// Help blocks B and G.
	s.key(35)
	if s.key(48) != noAction || s.key(34) != noAction {
		t.Fatal("help must block B and G keys")
	}
}

func TestGray32FrameBoundsRampBarcodeAndPatterns(t *testing.T) {
	for _, b := range []backend{backendGray32, backendDyn32} {
		for mode := 0; mode < len(modes); mode++ {
			s := state{backend: b, mode: mode, interval: 33 * time.Millisecond, segment: 2}
			a := renderGray32(s, 1, 0, "RUN", "LOG OK")
			c := renderGray32(s, 2, time.Second, "RUN", "LOG OK")

			// Every single pixel MUST be strictly within 0..31.
			var seen [32]bool
			for i, px := range a {
				if px > 31 {
					t.Fatalf("backend=%s mode=%d pixel[%d]=%d > 31", b, mode, i, px)
				}
				seen[px] = true
			}
			for i, px := range c {
				if px > 31 {
					t.Fatalf("backend=%s mode=%d frame2 pixel[%d]=%d > 31", b, mode, i, px)
				}
			}
			// All 32 gray levels 0..31 must be present in the calibration ramp.
			for r := 0; r < 32; r++ {
				if !seen[r] {
					t.Fatalf("backend=%s mode=%d missing gray level %d", b, mode, r)
				}
			}
			// Fixed black (31) and white (0) reference patches.
			if a[80*width+8] != 31 || a[80*width+285] != 0 {
				t.Fatalf("backend=%s mode=%d bad reference patches: left=%d right=%d", b, mode, a[80*width+8], a[80*width+285])
			}
			// Pattern must animate and remain deterministic.
			different := false
			for y := 68; y < 128; y++ {
				for x := 22; x < 272; x++ {
					if a[y*width+x] != c[y*width+x] {
						different = true
					}
				}
			}
			if !different {
				t.Fatalf("backend=%s mode=%d did not move", b, mode)
			}
			if a != renderGray32(s, 1, 0, "RUN", "LOG OK") {
				t.Fatalf("backend=%s mode=%d nondeterministic", b, mode)
			}
		}
	}

	// Verify 24-bit complementary barcode decoding in Gray32 frames.
	for _, id := range []uint32{0, 1, 12345, 0xabcdef, 0xffffff} {
		g := renderGray32(state{backend: backendGray32, interval: 500 * time.Millisecond}, id, 0, "RUN", "LOG OK")
		var got uint32
		for bit := 0; bit < 24; bit++ {
			x := 4 + bit*12 + 5
			top, bot := g[49*width+x], g[59*width+x]
			if (top != 31 && top != 0) || (bot != 31 && bot != 0) || top == bot {
				t.Fatalf("id=%d bit=%d invalid barcode pair (%d, %d)", id, bit, top, bot)
			}
			got <<= 1
			if top == 31 {
				got |= 1
			}
		}
		if got != id {
			t.Fatalf("decoded gray32 barcode %d want %d", got, id)
		}
	}
}

func TestOldCoreDegradationInLoop(t *testing.T) {
	// Starting with --backend dyn32 on an unsupported core degrades to KERNEL with EPD N/A,
	// and pressing B also stays on KERNEL without crashing.
	l := openSessionLog(t.TempDir())
	defer l.close()
	d := &fakeDisplay{keys: make(chan uint16, 10), epdOK: false}
	mockDisplay(t, d)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	d.hook = func(n int) error {
		switch n {
		case 1:
			d.keys <- 48 // B on old core
		case 2:
			d.keys <- 45 // X to quit
		}
		return nil
	}
	if err := playWithHold(ctx, state{backend: backendDyn32, interval: 33 * time.Millisecond}, l, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if len(d.fastBWFrames) != 0 || len(d.grayFrames) != 0 || d.dynBegins != 0 {
		t.Fatalf("EPD methods called on unsupported core: ops=%v", d.ops)
	}
	if len(d.frames) < 2 || !d.closed {
		t.Fatalf("expected kernel frames and clean close: frames=%d closed=%v", len(d.frames), d.closed)
	}
	l.flush()
	sawFallback := false
	for _, r := range readLog(t, l.path) {
		if r["kind"] == "epd-fallback" {
			sawFallback = true
		}
		if r["kind"] == "sample" && r["backend"] != "KERNEL" {
			t.Fatalf("sample logged non-KERNEL backend on old core: %v", r)
		}
	}
	if !sawFallback {
		t.Fatal("missing epd-fallback event in CSV")
	}
}

func TestAllFourBackendsCycleAndCSV(t *testing.T) {
	l := openSessionLog(t.TempDir())
	defer l.close()
	d := &fakeDisplay{keys: make(chan uint16, 16), epdOK: true}
	mockDisplay(t, d)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	stage := 0
	d.onDraw = func(op string, total int) error {
		// Wait for each backend to produce at least 1 full + 1 sample before pressing B.
		switch stage {
		case 0: // KERNEL: full + sample -> B to FAST_BW
			if len(d.frames) >= 2 {
				stage = 1
				d.keys <- 48
			}
		case 1: // FAST_BW: full + sample -> B to GRAY32
			if len(d.fastBWFrames) >= 2 {
				stage = 2
				d.keys <- 48
			}
		case 2: // GRAY32: full(native) + sample(fast) -> G to native clear
			if len(d.grayFrames) >= 2 {
				stage = 3
				d.keys <- 34
			}
		case 3: // GRAY32 native clear: full(native) + sample(native) -> B to DYN32
			if len(d.grayFrames) >= 4 {
				stage = 4
				d.keys <- 48
			}
		case 4: // DYN32: static settle + dyn_frame -> B back to KERNEL
			if len(d.dynFrames) >= 2 {
				stage = 5
				d.keys <- 48
			}
		case 5: // Back in KERNEL: must have released EPD and forced full refresh -> X quit
			if len(d.frames) >= 3 {
				stage = 6
				d.keys <- 45
			}
		}
		return nil
	}

	if err := playWithHold(ctx, state{backend: backendKernel, interval: 10 * time.Millisecond}, l, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if !d.closed || d.closedWithDyn || d.dynActive {
		t.Fatalf("unsafe close state: closed=%v closedWithDyn=%v dynActive=%v", d.closed, d.closedWithDyn, d.dynActive)
	}
	if d.dynBegins == 0 || d.dynEnds != d.dynBegins {
		t.Fatalf("mismatched dynamic lifecycle: begins=%d ends=%d ops=%v", d.dynBegins, d.dynEnds, d.ops)
	}
	if d.releases == 0 {
		t.Fatalf("expected releaseEPD when switching from DYN32 back to KERNEL; ops=%v", d.ops)
	}
	// First kernel frame after returning from EPD must be a full refresh.
	if len(d.full) < 3 || !d.full[2] {
		t.Fatalf("expected full refresh when returning to KERNEL from EPD: full=%v", d.full)
	}
	// Verify GRAY32 clear modes: settle=native, sample=fast, then after G: settle=native, sample=native.
	if len(d.grayClears) < 4 || d.grayClears[0] != grayClearNative || d.grayClears[1] != grayClearFastWhite || d.grayClears[2] != grayClearNative || d.grayClears[3] != grayClearNative {
		t.Fatalf("unexpected GRAY32 clear sequence: %v", d.grayClears)
	}
	// Verify every gray32 & dyn32 frame sent to hardware has all pixels in 0..31.
	for _, g := range append(d.grayFrames, d.dynFrames...) {
		for _, px := range g {
			if px > 31 {
				t.Fatalf("out-of-range gray pixel %d > 31", px)
			}
		}
	}

	// Verify CSV recorded all 4 backends.
	l.flush()
	seenBackends := map[string]bool{}
	for _, r := range readLog(t, l.path) {
		if r["kind"] == "sample" {
			seenBackends[r["backend"]] = true
		}
	}
	for _, want := range []string{"KERNEL", "FAST_BW", "GRAY32", "DYN32"} {
		if !seenBackends[want] {
			t.Fatalf("CSV missing sample rows for backend %s; got %v", want, seenBackends)
		}
	}
}

func TestDynamicSafetyOnPauseHelpAndTimeout(t *testing.T) {
	// Test 1: Pause, Help, Close Help, Resume, then Quit via BACK (158).
	t.Run("pause-help-resume-quit", func(t *testing.T) {
		l := openSessionLog(t.TempDir())
		defer l.close()
		d := &fakeDisplay{keys: make(chan uint16, 16), epdOK: true}
		mockDisplay(t, d)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		step := 0
		d.onDraw = func(op string, total int) error {
			switch step {
			case 0:
				if op == "dyn_frame" {
					step = 1
					d.keys <- 57 // SPACE: pause -> MUST call EndDynamic immediately!
				}
			case 1:
				if op == "gray32" { // paused static freeze frame
					if d.dynActive {
						return errors.New("dynActive still true while paused")
					}
					step = 2
					d.keys <- 35 // H: help
				}
			case 2:
				if op == "fast_bw" { // help screen rendered crisp 1-bit
					step = 3
					d.keys <- 35 // H: close help (stay paused)
				}
			case 3:
				if op == "gray32" {
					step = 4
					d.keys <- 28 // ENTER: resume -> new segment -> dyn_frame
				}
			case 4:
				if op == "dyn_frame" && len(d.dynFrames) >= 2 {
					step = 5
					d.keys <- 158 // BACK: quit -> MUST call EndDynamic + Close!
				}
			}
			return nil
		}

		if err := playWithHold(ctx, state{backend: backendDyn32, interval: 33 * time.Millisecond}, l, time.Millisecond); err != nil {
			t.Fatal(err)
		}
		if d.dynBegins != 2 || d.dynEnds != 2 || d.dynActive || d.closedWithDyn || !d.closed {
			t.Fatalf("unsafe dynamic pause/help/quit: begins=%d ends=%d active=%v closedWithDyn=%v ops=%v",
				d.dynBegins, d.dynEnds, d.dynActive, d.closedWithDyn, d.ops)
		}
	})

	// Test 2: Switching pattern (M), speed (U), or clean (C) while streaming DYN32 MUST call EndDynamic immediately.
	t.Run("pattern-speed-clean", func(t *testing.T) {
		l := openSessionLog(t.TempDir())
		defer l.close()
		d := &fakeDisplay{keys: make(chan uint16, 16), epdOK: true}
		mockDisplay(t, d)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		step := 0
		d.onDraw = func(op string, total int) error {
			if op != "dyn_frame" {
				return nil
			}
			switch step {
			case 0:
				step = 1
				d.keys <- 50 // M: pattern change
			case 1:
				step = 2
				d.keys <- 22 // U: 50ms speed change
			case 2:
				step = 3
				d.keys <- 46 // C: clean
			case 3:
				step = 4
				d.keys <- 45 // X: quit
			}
			return nil
		}
		if err := playWithHold(ctx, state{backend: backendDyn32, interval: 33 * time.Millisecond}, l, time.Millisecond); err != nil {
			t.Fatal(err)
		}
		if d.dynBegins != 4 || d.dynEnds != 4 || d.dynActive || d.closedWithDyn || !d.closed {
			t.Fatalf("expected 4 balanced begin/end pairs across M/U/C/X: begins=%d ends=%d active=%v ops=%v",
				d.dynBegins, d.dynEnds, d.dynActive, d.ops)
		}
	})

	// Test 3: Context timeout/signal while actively streaming DYN32 MUST call EndDynamic before Close.
	t.Run("context-cancel", func(t *testing.T) {
		l := openSessionLog(t.TempDir())
		defer l.close()
		d := &fakeDisplay{keys: make(chan uint16, 4), epdOK: true}
		mockDisplay(t, d)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		d.onDraw = func(op string, total int) error {
			if op == "dyn_frame" {
				cancel()
			}
			return nil
		}
		if err := playWithHold(ctx, state{backend: backendDyn32, interval: 33 * time.Millisecond}, l, time.Millisecond); err != nil {
			t.Fatal(err)
		}
		if d.dynBegins != 1 || d.dynEnds != 1 || d.dynActive || d.closedWithDyn || !d.closed {
			t.Fatalf("context cancel left HV active: begins=%d ends=%d active=%v closedWithDyn=%v ops=%v",
				d.dynBegins, d.dynEnds, d.dynActive, d.closedWithDyn, d.ops)
		}
		// Verify dyn_end happened strictly before close in ops log.
		endIdx, closeIdx := -1, -1
		for i, op := range d.ops {
			if op == "dyn_end" {
				endIdx = i
			}
			if op == "close" {
				closeIdx = i
			}
		}
		if endIdx < 0 || closeIdx < 0 || endIdx >= closeIdx {
			t.Fatalf("expected dyn_end before close, ops=%v", d.ops)
		}
	})
}

func TestDynamicBeginFailureDegradesToKernel(t *testing.T) {
	l := openSessionLog(t.TempDir())
	defer l.close()
	d := &fakeDisplay{
		keys:        make(chan uint16, 4),
		epdOK:       true,
		beginDynErr: errors.New("epd op 3 failed: -22"),
	}
	mockDisplay(t, d)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	d.onDraw = func(op string, total int) error {
		if op == "kernel" && len(d.frames) >= 1 {
			d.keys <- 45 // X quit after degraded to KERNEL
		}
		return nil
	}
	if err := playWithHold(ctx, state{backend: backendDyn32, interval: 33 * time.Millisecond}, l, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if len(d.frames) == 0 || !d.full[0] {
		t.Fatalf("expected fallback to KERNEL with full refresh, frames=%d full=%v", len(d.frames), d.full)
	}
	l.flush()
	sawDynFallback := false
	for _, r := range readLog(t, l.path) {
		if r["kind"] == "dyn-fallback" && strings.Contains(r["detail"], "-22") {
			sawDynFallback = true
		}
	}
	if !sawDynFallback {
		t.Fatal("expected dyn-fallback event in CSV")
	}
}

func TestBackendAndClearFlagValidation(t *testing.T) {
	old := createDisplay
	createDisplay = func() (display, error) { t.Fatal("opened hardware"); return nil, nil }
	defer func() { createDisplay = old }()

	for _, line := range []string{
		"--backend invalid",
		"--clear invalid",
		"--backend kernel --interval 50ms",
		"--backend gray32 --interval 33ms",
		"--backend dyn32 --interval 2s",
		"--backend fast_bw --interval 10ms",
	} {
		if err := run(strings.Fields(line)); err == nil {
			t.Fatalf("invalid flag accepted: %s", line)
		}
	}
}
