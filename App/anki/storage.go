package main

import (
	"fmt"
	"os"
	"path/filepath"

	"c1device"
)

const (
	defaultDecksDir = "/storage/mtp/Anki"
	defaultAnkiHome = "/storage/c1/anki"
)

func envOr(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func ankiHome() string {
	return envOr("C1_ANKI_HOME", defaultAnkiHome)
}

func ankiDecksDir() string {
	return envOr("C1_ANKI_DECKS_DIR", defaultDecksDir)
}

// Validate all destinations before creating directories so an unmounted
// /storage partition never causes data to be written to the root filesystem.
func prepareAnkiStorage() (string, string, error) {
	decksDir := ankiDecksDir()
	home := ankiHome()
	decksStateDir := filepath.Join(home, "decks")
	for _, path := range []string{decksDir, home, decksStateDir} {
		if err := c1device.RequireStoragePath(path); err != nil {
			return "", "", fmt.Errorf("storage check for %s: %w", path, err)
		}
	}
	for _, path := range []string{decksDir, home, decksStateDir} {
		if err := os.MkdirAll(path, 0755); err != nil {
			return "", "", fmt.Errorf("prepare directory %s: %w", path, err)
		}
	}
	return decksDir, home, nil
}
