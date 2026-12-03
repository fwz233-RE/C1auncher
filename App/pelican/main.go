package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"c1device"
)

var version = "dev"

const (
	defaultDynamicInterval   = 33 * time.Millisecond
	defaultFastBWInterval    = 150 * time.Millisecond
	defaultLegacyInterval    = 750 * time.Millisecond
	minInterval              = 30 * time.Millisecond
	maxInterval              = 5 * time.Second
	maxDynamicCustomInterval = 250 * time.Millisecond
)

type epdSession interface {
	DrawStaticGray32(c1device.Gray32Frame, c1device.GrayOptions) error
	DrawFastBW(c1device.Frame, bool) error
	BeginDynamic(bool) error
	DrawDynamicFrame(c1device.Gray32Frame, uint32) error
	EndDynamic() error
	Close() error
}

type backendMode int

const (
	modeDynamicGray32 backendMode = iota
	modeFastBW
	modeLegacyBW
)

type backendSelection struct {
	mode         backendMode
	session      epdSession
	dynamicBegun bool
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "pelican:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("pelican", flag.ContinueOnError)
	flags.SetOutput(out)
	showVersion := flags.Bool("version", false, "print version without accessing the device")
	preview := flags.String("preview", "", "write a looping 32-gray GIF preview (no device required)")
	interval := flags.Duration("interval", 0, "wait between frame submissions (default: auto; 30ms..5s)")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments")
	}
	if *showVersion {
		_, err := fmt.Fprintf(out, "pelican %s\n", version)
		return err
	}

	customInterval := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "interval" {
			customInterval = true
		}
	})
	if customInterval && (*interval < minInterval || *interval > maxInterval) {
		return fmt.Errorf("interval must be between %s and %s", minInterval, maxInterval)
	}
	if *preview != "" {
		previewInterval := defaultDynamicInterval
		if customInterval {
			previewInterval = *interval
		}
		return writePreview(*preview, previewInterval)
	}

	debug.SetMemoryLimit(16 << 20)
	debug.SetGCPercent(50)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	platform, err := c1device.OpenPlatform()
	if err != nil {
		return fmt.Errorf("open screen: %w", err)
	}
	defer func() { _ = platform.Close(); returnToDesktop() }()

	return runPlayback(
		ctx,
		platform,
		customInterval,
		*interval,
		openEPDSession,
		explicitResponseTablePath,
		detectResponseTablePath,
	)
}

func selectBackend(
	platform c1device.Platform,
	customInterval bool,
	interval time.Duration,
	openSession func(string) (epdSession, error),
	explicitResp func() string,
	detectResp func() string,
) backendSelection {
	gp, ok := platform.(c1device.Gray32Platform)
	if !ok || !gp.SupportsGray32() || openSession == nil {
		return backendSelection{mode: modeLegacyBW}
	}

	initialResp := ""
	if explicitResp != nil {
		initialResp = explicitResp()
	}
	sess, err := openSession(initialResp)
	if err != nil && initialResp != "" {
		initialResp = ""
		sess, err = openSession("")
	}
	if err != nil || sess == nil {
		return backendSelection{mode: modeLegacyBW}
	}

	// For long custom intervals, avoid holding dynamic HV open; step via FastBW instead.
	if customInterval && interval > maxDynamicCustomInterval {
		return backendSelection{mode: modeFastBW, session: sess}
	}

	if err := sess.BeginDynamic(true); err == nil {
		return backendSelection{
			mode:         modeDynamicGray32,
			session:      sess,
			dynamicBegun: true,
		}
	}

	// Compatibility with C1ancher 2.10.0: retry with explicit pixel_response.bin path if present.
	if initialResp == "" && detectResp != nil {
		if respPath := detectResp(); respPath != "" {
			_ = sess.Close()
			if sess2, err2 := openSession(respPath); err2 == nil && sess2 != nil {
				if err3 := sess2.BeginDynamic(true); err3 == nil {
					return backendSelection{
						mode:         modeDynamicGray32,
						session:      sess2,
						dynamicBegun: true,
					}
				}
				return backendSelection{mode: modeFastBW, session: sess2}
			}
			// Reopen session without response table for Tier-2 FastBW fallback.
			if sess3, err3 := openSession(""); err3 == nil && sess3 != nil {
				return backendSelection{mode: modeFastBW, session: sess3}
			}
			return backendSelection{mode: modeLegacyBW}
		}
	}

	// Tier-2 fallback: epd session available without dynamic response table -> differential FastBW.
	return backendSelection{mode: modeFastBW, session: sess}
}

func runPlayback(
	ctx context.Context,
	platform c1device.Platform,
	customInterval bool,
	interval time.Duration,
	openSession func(string) (epdSession, error),
	explicitResp func() string,
	detectResp func() string,
) error {
	sel := selectBackend(platform, customInterval, interval, openSession, explicitResp, detectResp)
	if sel.session != nil {
		defer func() { _ = sel.session.Close() }()
	}

	switch sel.mode {
	case modeDynamicGray32:
		frames := animationGray32Frames()
		return playDynamic(ctx, platform, sel.session, &frames, sel.dynamicBegun, customInterval, interval)
	case modeFastBW:
		frames := animationFrames()
		stepInterval := defaultFastBWInterval
		if customInterval {
			stepInterval = interval
		}
		return playFastBW(ctx, platform, sel.session, &frames, stepInterval)
	default:
		frames := animationFrames()
		stepInterval := defaultLegacyInterval
		if customInterval {
			stepInterval = interval
		}
		return play(ctx, platform, &frames, stepInterval)
	}
}

func isExitEvent(ev c1device.Event) bool {
	return ev.Key == c1device.KeyBack || (ev.Key == c1device.KeyRune && (ev.Rune == 'q' || ev.Rune == 'Q'))
}

func isPauseEvent(ev c1device.Event) bool {
	if ev.Repeat {
		return false
	}
	return ev.Key == c1device.KeyOK ||
		ev.Key == c1device.KeyPause ||
		(ev.Key == c1device.KeyRune && (ev.Rune == ' ' || ev.Rune == 'p' || ev.Rune == 'P'))
}

func playDynamic(
	ctx context.Context,
	platform c1device.Platform,
	session epdSession,
	frames *[frameCount]c1device.Gray32Frame,
	dynamicBegun bool,
	customInterval bool,
	interval time.Duration,
) error {
	dynamicActive := dynamicBegun
	if !dynamicActive {
		if err := session.BeginDynamic(true); err != nil {
			return fmt.Errorf("begin dynamic: %w", err)
		}
		dynamicActive = true
	}
	defer func() {
		if dynamicActive {
			_ = session.EndDynamic()
			dynamicActive = false
		}
	}()

	paused := false
	currentIdx := 0
	nextIdx := 0

	togglePause := func() error {
		if !paused {
			paused = true
			if dynamicActive {
				dynamicActive = false
				if err := session.EndDynamic(); err != nil {
					return fmt.Errorf("end dynamic: %w", err)
				}
			}
			if err := session.DrawStaticGray32(frames[currentIdx], c1device.GrayOptions{
				Clear: c1device.GrayClearFastWhite,
			}); err != nil {
				return fmt.Errorf("draw static pause frame: %w", err)
			}
			return nil
		}
		paused = false
		if err := session.BeginDynamic(false); err != nil {
			return fmt.Errorf("resume dynamic: %w", err)
		}
		dynamicActive = true
		return nil
	}

	var paceTimer *time.Timer
	if customInterval && interval > 0 {
		paceTimer = time.NewTimer(interval)
		if !paceTimer.Stop() {
			<-paceTimer.C
		}
		defer paceTimer.Stop()
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}

		// Drain pending input events without stalling 30fps frame streaming.
	drain:
		for {
			select {
			case <-ctx.Done():
				return nil
			case ev, ok := <-platform.Events():
				if !ok || isExitEvent(ev) {
					return nil
				}
				if isPauseEvent(ev) {
					if err := togglePause(); err != nil {
						return err
					}
					if paused {
						break drain
					}
				}
			default:
				break drain
			}
		}

		if paused {
			select {
			case <-ctx.Done():
				return nil
			case ev, ok := <-platform.Events():
				if !ok || isExitEvent(ev) {
					return nil
				}
				if isPauseEvent(ev) {
					if err := togglePause(); err != nil {
						return err
					}
				}
			}
			continue
		}

		start := time.Now()
		if err := session.DrawDynamicFrame(frames[nextIdx], 0); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("draw dynamic frame: %w", err)
		}
		currentIdx = nextIdx
		nextIdx = (nextIdx + 1) % frameCount

		if paceTimer != nil {
			if rem := interval - time.Since(start); rem > 0 {
				paceTimer.Reset(rem)
			waitPace:
				for {
					select {
					case <-ctx.Done():
						return nil
					case ev, ok := <-platform.Events():
						if !ok || isExitEvent(ev) {
							return nil
						}
						if isPauseEvent(ev) {
							if !paceTimer.Stop() {
								select {
								case <-paceTimer.C:
								default:
								}
							}
							if err := togglePause(); err != nil {
								return err
							}
							break waitPace
						}
					case <-paceTimer.C:
						break waitPace
					}
				}
			}
		}
	}
}

func playFastBW(
	ctx context.Context,
	platform c1device.Platform,
	session epdSession,
	frames *[frameCount]c1device.Frame,
	interval time.Duration,
) error {
	type jobKind uint8
	const (
		jobFastBW jobKind = iota
		jobStaticPause
	)
	type request struct {
		kind      jobKind
		index     int
		initWhite bool
	}
	jobs := make(chan request)
	results := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for job := range jobs {
			if job.kind == jobStaticPause {
				results <- session.DrawStaticGray32(packGray32(render(job.index)), c1device.GrayOptions{
					Clear: c1device.GrayClearFastWhite,
				})
			} else {
				results <- session.DrawFastBW(frames[job.index], job.initWhite)
			}
		}
	}()
	defer func() { close(jobs); <-done }()

	timer := time.NewTimer(interval)
	if !timer.Stop() {
		<-timer.C
	}
	defer timer.Stop()

	var ticks <-chan time.Time
	currentIdx := 0
	nextIdx := 0
	paused := false
	inFlight := false
	inFlightKind := jobFastBW
	pendingFreeze := false
	pendingResume := false
	needInitWhite := true

	submit := func(req request) bool {
		select {
		case <-ctx.Done():
			return false
		case jobs <- req:
			inFlight = true
			inFlightKind = req.kind
			return true
		}
	}

	if !submit(request{kind: jobFastBW, index: 0, initWhite: true}) {
		return nil
	}
	needInitWhite = false

	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-platform.Events():
			if !ok || isExitEvent(ev) {
				return nil
			}
			if isPauseEvent(ev) {
				if !paused {
					paused = true
					ticks = nil
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					pendingResume = false
					if !inFlight {
						if !submit(request{kind: jobStaticPause, index: currentIdx}) {
							return nil
						}
					} else {
						pendingFreeze = true
					}
				} else {
					paused = false
					pendingFreeze = false
					needInitWhite = true
					if !inFlight {
						nextIdx = (currentIdx + 1) % frameCount
						if !submit(request{kind: jobFastBW, index: nextIdx, initWhite: true}) {
							return nil
						}
						needInitWhite = false
					} else {
						pendingResume = true
					}
				}
			}
		case err := <-results:
			inFlight = false
			if err != nil {
				return fmt.Errorf("draw fast-bw frame: %w", err)
			}
			if inFlightKind == jobFastBW {
				currentIdx = nextIdx
			}
			if paused {
				if pendingFreeze {
					pendingFreeze = false
					if !submit(request{kind: jobStaticPause, index: currentIdx}) {
						return nil
					}
				}
				continue
			}
			if pendingResume {
				pendingResume = false
				nextIdx = (currentIdx + 1) % frameCount
				initW := needInitWhite
				needInitWhite = false
				if !submit(request{kind: jobFastBW, index: nextIdx, initWhite: initW}) {
					return nil
				}
				continue
			}
			timer.Reset(interval)
			ticks = timer.C
		case <-ticks:
			ticks = nil
			if paused || inFlight {
				continue
			}
			nextIdx = (currentIdx + 1) % frameCount
			initW := needInitWhite
			needInitWhite = false
			if !submit(request{kind: jobFastBW, index: nextIdx, initWhite: initW}) {
				return nil
			}
		}
	}
}

func play(ctx context.Context, platform c1device.Platform, frames *[frameCount]c1device.Frame, interval time.Duration) error {
	// One in-flight write, no accumulated frames. Slow IO runs separately so
	// keyboard and signals remain serviceable. Cleanup waits for that write.
	type request struct {
		index int
		full  bool
	}
	jobs := make(chan request)
	results := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for job := range jobs {
			results <- platform.Draw(frames[job.index], job.full)
		}
	}()
	defer func() { close(jobs); <-done }()
	timer := time.NewTimer(interval)
	if !timer.Stop() {
		<-timer.C
	}
	defer timer.Stop()
	var ticks <-chan time.Time
	index := 0
	paused := false
	inFlight := true
	select {
	case <-ctx.Done():
		return nil
	case jobs <- request{full: true}:
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case event, ok := <-platform.Events():
			if !ok || isExitEvent(event) {
				return nil
			}
			if isPauseEvent(event) {
				if !paused {
					paused = true
					ticks = nil
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
				} else {
					paused = false
					if !inFlight {
						timer.Reset(interval)
						ticks = timer.C
					}
				}
			}
		case err := <-results:
			inFlight = false
			if err != nil {
				return fmt.Errorf("draw frame: %w", err)
			}
			if !paused {
				timer.Reset(interval)
				ticks = timer.C
			}
		case <-ticks:
			ticks = nil
			if paused || inFlight {
				continue
			}
			index = (index + 1) % frameCount
			select {
			case <-ctx.Done():
				return nil
			case jobs <- request{index: index}:
				inFlight = true
			}
		}
	}
}
