package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"c1device"
)

var version = "dev"

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Printf("c1anki %s\n", version)
		return
	}
	if err := runWithDiagnostics(); err != nil {
		fmt.Fprintf(os.Stderr, "anki: %v\n", err)
		os.Exit(1)
	}
}

func run() (err error) {
	decksDir, home, err := prepareAnkiStorage()
	if err != nil {
		return err
	}
	uiFace, err := newAnkiFace(false)
	if err != nil {
		return err
	}
	defer uiFace.Close()
	bodyFace, err := newAnkiFace(true)
	if err != nil {
		return err
	}
	defer bodyFace.Close()

	app, err := newAnkiApp(decksDir, StateStore{Dir: home}, uiFace, bodyFace)
	if err != nil {
		return fmt.Errorf("scan decks: %w", err)
	}

	platform, err := c1device.OpenPlatform()
	if err != nil {
		return err
	}
	defer c1device.ReturnToDesktop()
	defer platform.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	if err := platform.Draw(app.render(), true); err != nil {
		return err
	}

	var saveTimer *time.Timer
	var saveChannel <-chan time.Time
	refreshes := 0

	save := func() {
		if saveErr := app.saveProgress(); saveErr != nil {
			app.message = "保存失败: " + saveErr.Error()
		}
	}
	defer func() {
		if saveTimer != nil {
			saveTimer.Stop()
		}
		err = saveProgressOnExit(app, err)
	}()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-saveChannel:
			save()
			saveChannel = nil
			if app.message != "" {
				if drawErr := platform.Draw(app.render(), false); drawErr != nil {
					return drawErr
				}
			}
		case event, ok := <-platform.Events():
			if !ok {
				return fmt.Errorf("input event stream closed unexpectedly")
			}
			if app.handleEvent(event) {
				return nil
			}
			if app.dirty {
				if saveTimer == nil {
					saveTimer = time.NewTimer(750 * time.Millisecond)
				} else {
					if !saveTimer.Stop() {
						select {
						case <-saveTimer.C:
						default:
						}
					}
					saveTimer.Reset(750 * time.Millisecond)
				}
				saveChannel = saveTimer.C
			}
			refreshes++
			full := app.forceFull || refreshes%10 == 0
			app.forceFull = false
			if full {
				refreshes = 0
			}
			if err := platform.Draw(app.render(), full); err != nil {
				return fmt.Errorf("draw view=%d key=%d rune=%q: %w", app.view, event.Key, event.Rune, err)
			}
		}
	}
}

func saveProgressOnExit(app *ankiApp, prior error) error {
	if err := app.saveProgress(); err != nil {
		return errors.Join(prior, fmt.Errorf("save progress on exit: %w", err))
	}
	return prior
}
