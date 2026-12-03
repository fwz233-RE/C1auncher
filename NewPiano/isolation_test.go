package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func legacyName() string { return "pi" + "nao" }

func TestIsolationDefaultPathsNeverReferenceLegacyApp(t *testing.T) {
	if deviceDefaultDataDirectory != "/storage/c1/newpiano" {
		t.Fatalf("deviceDefaultDataDirectory = %q, want /storage/c1/newpiano", deviceDefaultDataDirectory)
	}
	if removableMusicDirectory != "/storage/mtp/Music/NewPiano" {
		t.Fatalf("removableMusicDirectory = %q, want /storage/mtp/Music/NewPiano", removableMusicDirectory)
	}
	now := time.Date(2026, 12, 3, 15, 4, 5, 123456789, time.UTC)
	wavPath := exportName(removableMusicDirectory, now)
	if !strings.HasPrefix(wavPath, "/storage/mtp/Music/NewPiano/newpiano-") || !strings.HasSuffix(wavPath, ".wav") {
		t.Fatalf("unexpected exportName: %q", wavPath)
	}
	legacy := legacyName()
	for _, s := range []string{deviceDefaultDataDirectory, removableMusicDirectory, wavPath, envDataDirPrimary, envDataDirSecondary, envExportDirPrimary, envExportDirSecondary} {
		if strings.Contains(strings.ToLower(s), legacy) {
			t.Fatalf("legacy identifier leaked into %q", s)
		}
	}
}

func TestIsolationEnvVarsAndLegacyEnvIgnored(t *testing.T) {
	// Setting legacy environment variables must have zero effect on NewPiano.
	legacyUpper := strings.ToUpper(legacyName())
	t.Setenv(legacyUpper+"_DATA_DIR", "/tmp/legacy-should-be-ignored")
	t.Setenv("C1_"+legacyUpper+"_DATA_DIR", "/tmp/legacy-should-be-ignored-2")
	t.Setenv(envDataDirPrimary, "")
	t.Setenv(envDataDirSecondary, "")
	if got := defaultSongPath(); strings.Contains(strings.ToLower(got), "legacy") || strings.Contains(strings.ToLower(got), legacyName()) {
		t.Fatalf("defaultSongPath leaked legacy env: %q", got)
	}

	secondaryDir := filepath.Join(t.TempDir(), "secondary")
	t.Setenv(envDataDirSecondary, secondaryDir)
	if got, want := defaultSongPath(), secondaryDir+"/song.json"; got != want {
		t.Fatalf("NEWPIANO_DATA_DIR: got %q, want %q", got, want)
	}

	primaryDir := filepath.Join(t.TempDir(), "primary")
	t.Setenv(envDataDirPrimary, primaryDir)
	if got, want := defaultSongPath(), primaryDir+"/song.json"; got != want {
		t.Fatalf("C1_NEWPIANO_DATA_DIR should take precedence: got %q, want %q", got, want)
	}

	// Export directory env vars.
	t.Setenv(envExportDirPrimary, "")
	t.Setenv(envExportDirSecondary, "")
	if got := defaultExportDirectory(); got != removableMusicDirectory {
		t.Fatalf("defaultExportDirectory = %q, want %q", got, removableMusicDirectory)
	}
	expSecondary := filepath.Join(t.TempDir(), "exp-sec")
	t.Setenv(envExportDirSecondary, expSecondary)
	if got := defaultExportDirectory(); got != expSecondary {
		t.Fatalf("NEWPIANO_EXPORT_DIR = %q, want %q", got, expSecondary)
	}
	expPrimary := filepath.Join(t.TempDir(), "exp-pri")
	t.Setenv(envExportDirPrimary, expPrimary)
	if got := defaultExportDirectory(); got != expPrimary {
		t.Fatalf("C1_NEWPIANO_EXPORT_DIR = %q, want %q", got, expPrimary)
	}
}

func TestIsolationSessionRecordStaysInOwnDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "newpiano-data")
	songPath := filepath.Join(dir, "song.json")
	writeSessionRecord(songPath, "running", nil)
	recordPath := filepath.Join(dir, "last-session.json")
	if _, err := os.Stat(recordPath); err != nil {
		t.Fatalf("expected session record in isolated dir: %v", err)
	}
}
