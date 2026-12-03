package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"
)

var version = "0.1.2"
var createDisplay = openDisplay

const settleDelay = 2 * time.Second

type display interface {
	draw(frame, bool) error
	drawFastBW(frame, bool) error
	drawStaticGray32(gray32Frame, grayClearMode) error
	beginDynamic(bool) error
	drawDynamicFrame(gray32Frame, uint32) error
	endDynamic() error
	releaseEPD() error
	supportsEPD() bool
	events() <-chan uint16
	close() error
}

type state struct {
	interval      time.Duration
	savedInterval time.Duration
	backend       backend
	grayNative    bool
	mode          int
	segment       uint32
	paused, help  bool
	epdSupported  bool
	notice        string
}

func (s state) grayClearMode() grayClearMode {
	if s.grayNative {
		return grayClearNative
	}
	return grayClearFastWhite
}

func (s *state) clampInterval() {
	minI := s.backend.minInterval()
	maxI := s.backend.maxInterval()
	if s.interval < minI {
		s.interval = minI
	}
	if s.interval > maxI {
		s.interval = maxI
	}
}

type action int

const (
	noAction action = iota
	showUI
	showNotice
	newSegment
	quit
)

var presets = [...]time.Duration{
	1000 * time.Millisecond, // Q / 1
	700 * time.Millisecond,  // W / 2
	500 * time.Millisecond,  // E / 3
	300 * time.Millisecond,  // R / 4
	200 * time.Millisecond,  // T / 5
	100 * time.Millisecond,  // Y / 6
	50 * time.Millisecond,   // U / 7 (FAST_BW / DYN32)
	33 * time.Millisecond,   // I / 8 (FAST_BW / DYN32)
}

func (s *state) key(k uint16) action {
	switch k {
	case 1, 45, 102, 158:
		return quit // ESC, X, HOME, BACK
	case 116, 143:
		return noAction // power belongs to the system
	case 35: // H
		s.help = !s.help
		s.paused = true
		return showUI
	case 28, 352, 57, 25: // ENTER, OK, SPACE, P
		if s.help {
			s.help = false
			s.paused = true
			return showUI
		}
		s.paused = !s.paused
		if s.paused {
			return showUI
		}
		return newSegment
	}
	if s.help {
		return noAction
	}
	old := s.interval
	switch {
	case k == 48: // B: cycle backend (KERNEL -> FAST_BW -> GRAY32 -> DYN32)
		if !s.epdSupported {
			s.notice = "EPD N/A"
			return showNotice
		}
		prev := s.backend
		s.backend = (s.backend + 1) % backendCount
		s.notice = ""
		if s.backend == backendDyn32 {
			s.savedInterval = s.interval
			s.interval = 33 * time.Millisecond
		} else if prev == backendDyn32 {
			if s.savedInterval >= s.backend.minInterval() && s.savedInterval <= s.backend.maxInterval() {
				s.interval = s.savedInterval
			}
			s.savedInterval = 0
		}
		s.clampInterval()
		return newSegment
	case k == 34: // G: toggle GRAY32 clear mode (FAST / NATIVE)
		if s.backend != backendGray32 {
			return noAction
		}
		s.grayNative = !s.grayNative
		s.notice = ""
		return newSegment
	case k >= 16 && k <= 23: // Physical Q W E R T Y U I keys; no number row required.
		s.interval = presets[k-16]
	case k >= 2 && k <= 9: // Optional number-row aliases on external keyboards.
		s.interval = presets[k-2]
	case k == 106 || k == 13 || k == 78:
		// right, =/+, keypad + : faster
		if s.interval > 100*time.Millisecond {
			s.interval -= 50 * time.Millisecond
		} else if s.interval > 50*time.Millisecond {
			s.interval = 50 * time.Millisecond
		} else {
			s.interval = 33 * time.Millisecond
		}
	case k == 105 || k == 12 || k == 74:
		// left, -, keypad - : slower
		if s.interval < 50*time.Millisecond {
			s.interval = 50 * time.Millisecond
		} else if s.interval < 100*time.Millisecond {
			s.interval = 100 * time.Millisecond
		} else {
			s.interval += 50 * time.Millisecond
		}
	case k == 50 || k == 15:
		s.mode = (s.mode + 1) % len(modes)
		s.notice = ""
		return newSegment
	case k == 46:
		s.notice = ""
		return newSegment // C: clean; R selects the 300ms preset.
	default:
		return noAction
	}
	s.clampInterval()
	if s.interval == old {
		return noAction
	}
	s.notice = ""
	return newSegment
}

type dynBeginError struct {
	err error
}

func (e dynBeginError) Error() string { return e.err.Error() }
func (e dynBeginError) Unwrap() error { return e.err }

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "refresh-test:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("refresh-test", flag.ContinueOnError)
	ver := fs.Bool("version", false, "print version; no hardware")
	interval := fs.Duration("interval", 700*time.Millisecond, "post-submission wait (100ms..2s kernel/gray32, 33ms..2s fast_bw, 33ms..1s dyn32)")
	duration := fs.Duration("duration", 30*time.Minute, "session time limit, 1s..1h")
	mode := fs.String("pattern", "move", "move, flip, or scene")
	backendFlag := fs.String("backend", "kernel", "display backend: kernel, fast_bw, gray32, or dyn32")
	clearFlag := fs.String("clear", "fast", "gray32 sample clear mode: fast or native")
	logDir := fs.String("log-dir", "", "CSV directory; default /storage/mtp/RefreshTest, fallback /tmp/RefreshTest")
	preview := fs.String("preview", "", "write host preview PNG without opening hardware or logs")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if *ver {
		fmt.Println("refresh-test", version)
		return nil
	}
	b, err := parseBackend(*backendFlag)
	if err != nil {
		return err
	}
	clr, err := parseGrayClearMode(*clearFlag)
	if err != nil {
		return err
	}
	intervalExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "interval" {
			intervalExplicit = true
		}
	})
	chosenInterval := *interval
	if b == backendDyn32 && !intervalExplicit {
		chosenInterval = 33 * time.Millisecond
	}
	if chosenInterval < b.minInterval() || chosenInterval > b.maxInterval() {
		return fmt.Errorf("interval must be %s..%s for %s", b.minInterval(), b.maxInterval(), b.String())
	}
	if *duration < time.Second || *duration > time.Hour {
		return errors.New("duration must be 1s..1h")
	}
	s := state{
		interval:   chosenInterval,
		backend:    b,
		grayNative: clr == grayClearNative,
	}
	switch *mode {
	case "move":
	case "flip":
		s.mode = 1
	case "scene":
		s.mode = 2
	default:
		return errors.New("pattern must be move, flip, or scene")
	}
	if *preview != "" {
		if s.backend.isGray() {
			return writePreviewGray32(*preview, renderGray32(s, 12345, 1234*time.Millisecond, "RUN", "LOG OK"))
		}
		return writePreview(*preview, render(s, 12345, 1234*time.Millisecond, "RUN", "LOG OK"))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *duration)
	defer cancel()
	log := openSessionLog(*logDir)
	defer log.close()
	return play(ctx, s, log)
}

func busyError(err error) bool {
	// errors.Join may include a write-busy result AND a fatal failure to
	// restore fast-refresh mode. Only retry if every cause is transient.
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		causes := joined.Unwrap()
		if len(causes) == 0 {
			return false
		}
		for _, cause := range causes {
			if !busyError(cause) {
				return false
			}
		}
		return true
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		return busyError(wrapped.Unwrap())
	}
	return err == syscall.EAGAIN || err == syscall.EBUSY
}

func play(ctx context.Context, s state, log *sessionLog) error {
	return playWithHold(ctx, s, log, settleDelay)
}

func playWithHold(ctx context.Context, s state, log *sessionLog, hold time.Duration) (result error) {
	d, err := createDisplay()
	if err != nil {
		log.event("open-error", s, err.Error())
		return err
	}
	dynActive := false
	stopDynamic := func(reason string) error {
		if !dynActive {
			return nil
		}
		dynActive = false
		endErr := d.endDynamic()
		if endErr != nil {
			log.event("dyn-end", s, fmt.Sprintf("%s; err=%v", reason, endErr))
		} else {
			log.event("dyn-end", s, reason)
		}
		return endErr
	}
	defer requestDesktopOnExit()
	defer func() {
		result = errors.Join(result, stopDynamic("exit"), d.close())
		log.event("exit", s, fmt.Sprint(result))
	}()

	s.epdSupported = d.supportsEPD()
	if s.backend.isEPD() && !s.epdSupported {
		s.backend = backendKernel
		s.clampInterval()
		s.notice = "EPD N/A"
		log.event("epd-fallback", s, "epd unsupported; degraded to KERNEL")
	}

	var id uint32
	displayReady := false
	var segmentStart time.Time
	// A new segment starts with full cleaning, followed by a fixed hold. The
	// hold is only a protocol convention, NOT a measured display-ready signal.
	needFull, settling := true, false
	uiPending := false
	uiFailures := 0
	fullFailures := 0
	timer := time.NewTimer(0)
	defer timer.Stop()
	reset := func(delay time.Duration) {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(delay)
	}
	s.segment = 1
	log.event("segment", s, fmt.Sprintf("startup; epd_supported=%t", s.epdSupported))

	submit := func(kind, label string, full bool) (time.Duration, error) {
		id++
		full = full || !displayReady
		elapsed := time.Duration(0)
		if !segmentStart.IsZero() && kind == "sample" {
			elapsed = time.Since(segmentStart)
		}
		var bwFrame frame
		var grayFrame gray32Frame
		useGray := !s.help && s.backend.isGray()
		if s.help {
			bwFrame = helpFrame()
		} else if useGray {
			grayFrame = renderGray32(s, id, elapsed, label, log.label())
		} else {
			bwFrame = render(s, id, elapsed, label, log.label())
		}

		// Rendering is intentionally outside the draw-call measurement.
		start := time.Since(log.started)
		var drawErr error
		extraDetail := ""
		switch s.backend {
		case backendKernel:
			drawErr = d.draw(bwFrame, full)
		case backendFastBW:
			drawErr = d.drawFastBW(bwFrame, full || s.help)
		case backendGray32:
			if s.help {
				drawErr = d.drawFastBW(bwFrame, true)
			} else {
				clr := s.grayClearMode()
				if full || kind == "full" {
					clr = grayClearNative
				}
				drawErr = d.drawStaticGray32(grayFrame, clr)
				extraDetail = "clear=" + clr.csvName()
			}
		case backendDyn32:
			if s.help {
				drawErr = d.drawFastBW(bwFrame, true)
			} else if kind == "full" || kind == "ui" || s.paused {
				// Keep panel HV OFF during SETTLE and PAUSED by drawing static 32-gray.
				clr := grayClearFastWhite
				if full || kind == "full" {
					clr = grayClearNative
				}
				drawErr = d.drawStaticGray32(grayFrame, clr)
				extraDetail = "clear=" + clr.csvName()
			} else {
				if !dynActive {
					if beginErr := d.beginDynamic(false); beginErr != nil {
						drawErr = dynBeginError{err: beginErr}
					} else {
						dynActive = true
					}
				}
				if drawErr == nil {
					drawErr = d.drawDynamicFrame(grayFrame, 0)
				}
			}
		}
		end := time.Since(log.started)
		if drawErr == nil {
			displayReady = true
		}
		status := "accepted"
		detail := extraDetail
		if drawErr != nil {
			status = "error"
			detail = drawErr.Error()
			if busyError(drawErr) {
				status = "busy"
			}
		}
		log.attempt(kind, s, id, start, end, elapsed, full, status, detail)
		return end - start, drawErr
	}

	handleKey := func(k uint16) (bool, error) {
		prevBackend := s.backend
		a := s.key(k)
		if a == noAction {
			return false, nil
		}
		log.event("key", s, fmt.Sprintf("key=%d", k))
		if a == quit {
			if endErr := stopDynamic("quit"); endErr != nil {
				return true, endErr
			}
			return true, nil
		}
		if a == showNotice {
			if s.paused {
				uiPending, uiFailures = true, 0
				reset(0)
			} else {
				reset(0)
			}
			return false, nil
		}
		if a == newSegment {
			if endErr := stopDynamic("new-segment"); endErr != nil {
				return true, endErr
			}
			if prevBackend.isEPD() && !s.backend.isEPD() {
				if relErr := d.releaseEPD(); relErr != nil {
					return true, relErr
				}
				displayReady = false
			}
			s.segment++
			segmentStart = time.Time{}
			needFull, settling, fullFailures = true, false, 0
			uiPending = false
			log.event("segment", s, "setting/resume/clean")
			reset(0)
			return false, nil
		}
		// showUI: pausing or toggling help interrupts the test and immediately
		// disables dynamic HV. Resuming creates a fresh segment.
		if endErr := stopDynamic("pause/help"); endErr != nil {
			return true, endErr
		}
		needFull, settling = false, false
		uiPending, uiFailures = true, 0
		reset(0)
		return false, nil
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case k, ok := <-d.events():
			if !ok {
				return errors.New("input devices disconnected")
			}
			done, err := handleKey(k)
			if done {
				return err
			}
		case <-timer.C:
			// Give cancellation and keypresses priority before drawing, so
			// continuous 30fps DYN32 frames never starve Pause/Help/Exit.
			select {
			case <-ctx.Done():
				return nil
			case k, ok := <-d.events():
				if !ok {
					return errors.New("input devices disconnected")
				}
				done, err := handleKey(k)
				if done {
					return err
				}
				continue
			default:
			}

			if uiPending {
				_, err := submit("ui", "PAUSED", false)
				if err != nil {
					if !busyError(err) {
						return err
					}
					uiFailures++
					if uiFailures >= 8 {
						return fmt.Errorf("UI remained busy after 8 attempts: %w", err)
					}
					reset(250 * time.Millisecond)
					continue
				}
				uiPending = false
				reset(time.Second)
				continue
			}
			if needFull {
				label := "SETTLE"
				if s.paused {
					label = "PAUSED"
				}
				_, err := submit("full", label, true)
				if err != nil {
					if !busyError(err) {
						return err
					}
					fullFailures++
					if fullFailures >= 8 {
						return fmt.Errorf("full refresh remained busy after 8 attempts: %w", err)
					}
					reset(250 * time.Millisecond)
					continue
				}
				needFull, settling = false, true
				reset(hold)
				continue
			}
			if settling {
				settling = false
				segmentStart = time.Now()
				log.event("ready", s, "2s software hold elapsed; physical readiness unknown")
			}
			if s.paused {
				// No periodic redraws while paused, but persist buffered logs.
				log.flush()
				reset(time.Second)
				continue
			}
			if segmentStart.IsZero() {
				segmentStart = time.Now()
			}
			drawDur, err := submit("sample", "RUN", false)
			if err != nil {
				var dynErr dynBeginError
				if errors.As(err, &dynErr) {
					_ = d.releaseEPD()
					displayReady = false
					s.backend = backendKernel
					s.clampInterval()
					s.notice = "DYN N/A"
					s.segment++
					segmentStart = time.Time{}
					needFull, settling, fullFailures = true, false, 0
					log.event("dyn-fallback", s, dynErr.Error())
					reset(0)
					continue
				}
				if !busyError(err) {
					return err
				}
			}
			// No ticker or pending frame queue. Busy attempts are recorded,
			// then normal pacing continues with a new ID, without retry bursts.
			if s.backend == backendDyn32 {
				if s.interval <= 33*time.Millisecond {
					reset(0)
				} else {
					wait := s.interval - drawDur
					if wait < 0 {
						wait = 0
					}
					reset(wait)
				}
			} else {
				reset(s.interval)
			}
		}
	}
}
