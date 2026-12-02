package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// StateStore persists deck progress and lightweight deck summaries atomically.
type StateStore struct {
	Dir string
}

type DeckSummary struct {
	Key     string `json:"key"`
	Size    int64  `json:"size"`
	ModUnix int64  `json:"mod_unix"`
	Total   int    `json:"total"`
}

func (s StateStore) deckStatePath(deckKey string) string {
	return filepath.Join(s.Dir, "decks", deckKey+".json")
}

func (s StateStore) summaryPath() string {
	return filepath.Join(s.Dir, "summary-cache.json")
}

func (s StateStore) LoadDeckState(deckKey, deckName string, now time.Time) (*DeckState, error) {
	path := s.deckStatePath(deckKey)
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return newDeckState(deckName, now), nil
		}
		return nil, err
	}
	var state DeckState
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, fmt.Errorf("parse state %s: %w", filepath.Base(path), err)
	}
	state.DeckName = deckName
	state.ensureToday(now)
	return &state, nil
}

func (s StateStore) SaveDeckState(deckKey string, state *DeckState) error {
	if state == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Join(s.Dir, "decks"), 0755); err != nil {
		return err
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return writeFileAtomic(s.deckStatePath(deckKey), data, 0600)
}

func (s StateStore) LoadSummaries() map[string]DeckSummary {
	raw, err := os.ReadFile(s.summaryPath())
	if err != nil {
		return make(map[string]DeckSummary)
	}
	var cache map[string]DeckSummary
	if err := json.Unmarshal(raw, &cache); err != nil || cache == nil {
		return make(map[string]DeckSummary)
	}
	return cache
}

func (s StateStore) SaveSummaries(cache map[string]DeckSummary) error {
	if err := os.MkdirAll(s.Dir, 0755); err != nil {
		return err
	}
	data, err := json.Marshal(cache)
	if err != nil {
		return err
	}
	return writeFileAtomic(s.summaryPath(), data, 0600)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		// Ignore Chmod errors on filesystems that don't support POSIX modes.
		_ = err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	ok = true
	return nil
}
