package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"
)

var version = "dev"

type keyInput struct {
	name string
	exit bool
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Printf("c1usb-audio %s\n", version)
		return
	}
	if closeLog := openDebugLog(); closeLog != nil {
		defer closeLog()
	}
	if err := run(); err != nil {
		log.Printf("usb-audio: %v", err)
		fmt.Fprintf(os.Stderr, "usb-audio: %v\n", err)
		os.Exit(1)
	}
}

func openDebugLog() func() {
	path := os.Getenv("C1_USB_AUDIO_LOG")
	if path == "" {
		path = "/tmp/c1usb-audio.log"
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return nil
	}
	log.SetOutput(file)
	log.Printf("starting USB Audio %s", version)
	return func() { _ = file.Close() }
}

func run() (err error) {
	signal.Ignore(syscall.SIGHUP)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	platform, err := openPlatform()
	if err != nil {
		return fmt.Errorf("initialize platform: %w", err)
	}
	explicitExit := false
	defer func() {
		if explicitExit {
			requestDesktopOnExit()
		}
	}()
	defer func() {
		log.Printf("exit: releasing platform")
		platform.close()
		log.Printf("exit: platform released")
	}()
	log.Printf("platform initialized")

	service := newAudioService()
	serviceCtx, cancelService := context.WithCancel(ctx)
	var startDone chan error
	defer func() {
		cancelService()
		if startDone != nil {
			log.Printf("exit: waiting for audio startup")
			if startErr := <-startDone; startErr != nil && !errors.Is(startErr, context.Canceled) {
				log.Printf("exit: audio startup ended: %v", startErr)
			}
		}
		log.Printf("exit: closing audio service")
		if closeErr := service.Close(); closeErr != nil {
			log.Printf("restore USB Audio state: %v", closeErr)
			if err == nil {
				err = closeErr
			}
		}
	}()
	state := audioState{version: version, errorMessage: "STARTING AUDIO"}
	last := renderAudio(state)
	if err := platform.draw(last, true); err != nil {
		return fmt.Errorf("draw initial screen: %w", err)
	}
	ready := false
	start := func() {
		startDone = make(chan error, 1)
		go func(done chan error) {
			done <- service.Start(serviceCtx)
		}(startDone)
	}
	finishStart := func(startErr error) {
		startDone = nil
		if startErr != nil {
			log.Printf("audio startup failed: %v", startErr)
			state.errorMessage = "AUDIO ERROR - R RETRY"
			return
		}
		ready = true
		state.errorMessage = ""
		physicalCard, gadgetCard := service.cardNames()
		log.Printf("audio service started: physical=%s gadget=%s", physicalCard, gadgetCard)
	}
	refresh := func() error {
		state.usbConnected = ready && service.usbConnected()
		displayError := state.errorMessage
		if ready {
			state.speakerOn, state.microphoneOn = service.enabledStates()
			state.speakerMuted, state.microphoneMuted = service.mutedStates()
			if volume, volumeErr := service.speakerVolumePercent(); volumeErr == nil {
				state.speakerVolume = volume
			}
			if displayError == "" {
				if healthErr := service.healthError(); healthErr != nil {
					displayError = "AUDIO RECOVERING"
				}
			}
		}
		frameState := state
		frameState.errorMessage = displayError
		next := renderAudio(frameState)
		if next == last {
			return nil
		}
		if err := platform.draw(next, false); err != nil {
			return err
		}
		last = next
		return nil
	}
	start()
	if err := refresh(); err != nil {
		return fmt.Errorf("draw audio status: %w", err)
	}
	log.Printf("screen displayed")
	events := platform.events()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case startErr := <-startDone:
			finishStart(startErr)
		case <-ticker.C:
		case event, ok := <-events:
			if !ok {
				events = nil
				log.Printf("input unavailable; keeping audio and display active")
				continue
			}
			log.Printf("input: name=%s exit=%t", event.name, event.exit)
			if event.exit {
				explicitExit = true
				log.Printf("exit key received: %s", event.name)
				state.errorMessage = "EXITING"
				_ = refresh()
				return nil
			}
			switch event.name {
			case "Q", "W":
				if !ready {
					continue
				}
				var toggleErr error
				if event.name == "Q" {
					toggleErr = service.SetSpeakerEnabled(!state.speakerOn)
				} else {
					toggleErr = service.SetMicrophoneEnabled(!state.microphoneOn)
				}
				if toggleErr != nil {
					log.Printf("audio switch failed: %v", toggleErr)
					state.errorMessage = "SWITCH FAILED - TRY AGAIN"
				} else {
					state.errorMessage = ""
				}
			case "R":
				if !ready && startDone == nil {
					service = newAudioService()
					start()
				}
			case "VOLUMEUP", "VOLUMEDOWN":
				if !ready {
					continue
				}
				delta := volumeStep
				if event.name == "VOLUMEDOWN" {
					delta = -volumeStep
				}
				if volumeErr := service.adjustSpeakerVolume(delta); volumeErr != nil {
					log.Printf("speaker volume failed: %v", volumeErr)
					state.errorMessage = "VOLUME FAILED - TRY AGAIN"
				} else {
					state.errorMessage = ""
				}
			}
		}
		if err := refresh(); err != nil {
			return fmt.Errorf("refresh screen: %w", err)
		}
	}
}
