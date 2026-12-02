package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"

	"c1device"
)

// Keep fatal diagnostics outside the deck directory and bounded in size.
func runWithDiagnostics() (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("panic: %v\n%s", recovered, debug.Stack())
		}
		if err != nil {
			writeFailureLog(err)
		}
	}()
	return run()
}

func writeFailureLog(err error) {
	home := ankiHome()
	if c1device.RequireStoragePath(filepath.Join(home, "last-error.log")) != nil {
		return
	}
	if os.MkdirAll(home, 0755) != nil {
		return
	}
	text := fmt.Sprintf("%s anki %s\n%v\n", time.Now().Format(time.RFC3339), version, err)
	if len(text) > 64*1024 {
		text = text[:64*1024]
	}
	_ = os.WriteFile(filepath.Join(home, "last-error.log"), []byte(text), 0600)
}
