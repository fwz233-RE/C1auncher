package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWaitForCardsHonorsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := waitForCards(ctx, time.Hour)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("waitForCards error = %v, want context.Canceled", err)
	}
}

func TestChooseCards(t *testing.T) {
	physical, gadget := chooseCards([]audioCard{
		{index: 0, name: "halley6"},
		{index: 1, name: "UAC1Gadget"},
	})
	if physical != "hw:halley6,0" || gadget != "hw:UAC1Gadget,0" {
		t.Fatalf("chooseCards() = %q, %q", physical, gadget)
	}
}

func TestChooseCardsUsesCodecName(t *testing.T) {
	physical, gadget := chooseCards([]audioCard{
		{index: 2, name: "es8326"},
		{index: 3, name: "C1 USB Audio"},
	})
	if physical != "hw:es8326,0" || gadget != "hw:C1 USB Audio,0" {
		t.Fatalf("chooseCards() = %q, %q", physical, gadget)
	}
}

func TestPrepareAndCloseRestoresGadget(t *testing.T) {
	fs := newFakeConfigFS()
	s := newTestAudioService(fs)
	if err := s.prepareGadget(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got := string(fs.data[udcPath]); got != "dummy\n" {
		t.Fatalf("UDC after Close = %q, want %q", got, "dummy\\n")
	}
	if fs.files[functionPath] || fs.files[functionLink] {
		t.Fatalf("temporary USB Audio state remains: %#v", fs.files)
	}
}

func TestPrepareFailureCanBeRolledBack(t *testing.T) {
	for _, failAt := range []string{"write-attr", "symlink", "rebind"} {
		t.Run(failAt, func(t *testing.T) {
			fs := newFakeConfigFS()
			fs.failOnce = failAt
			s := newTestAudioService(fs)
			if err := s.prepareGadget(); err == nil {
				t.Fatal("prepareGadget succeeded despite injected failure")
			}
			if err := s.Close(); err != nil {
				t.Fatalf("Close rollback: %v", err)
			}
			if got := string(fs.data[udcPath]); got != "dummy\n" {
				t.Fatalf("UDC after rollback = %q, want %q", got, "dummy\\n")
			}
			if fs.files[functionPath] || fs.files[functionLink] {
				t.Fatalf("rollback left temporary state: %#v", fs.files)
			}
		})
	}
}

func TestCloseReportsRestoreErrorsAndIsIdempotent(t *testing.T) {
	fs := newFakeConfigFS()
	s := newTestAudioService(fs)
	if err := s.prepareGadget(); err != nil {
		t.Fatal(err)
	}
	fs.failOnce = "restore"
	if err := s.Close(); err == nil || !strings.Contains(err.Error(), "restore USB gadget UDC") {
		t.Fatalf("Close error = %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close = %v", err)
	}
}

func TestRuntimeAudioSwitches(t *testing.T) {
	fs := newFakeConfigFS()
	mixer := &fakeMixer{}
	s := newTestAudioService(fs)
	s.mixer = mixer
	s.speakerCard = "hw:0,0"
	s.speakerOriginal = true
	s.bridges = []*audioBridge{
		newAudioBridge(context.Background(), "computer playback", "source", "destination"),
		newAudioBridge(context.Background(), "microphone capture", "source", "destination"),
	}
	if err := s.SetSpeakerEnabled(false); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMicrophoneEnabled(false); err != nil {
		t.Fatal(err)
	}
	if len(mixer.setCalls) != 1 || mixer.setCalls[0].enabled {
		t.Fatalf("speaker switch calls = %#v", mixer.setCalls)
	}
	for _, bridge := range s.bridges {
		bridge.mu.Lock()
		enabled := bridge.enabled
		bridge.mu.Unlock()
		if enabled {
			t.Fatal("bridge remained enabled after Disable")
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeAudioSwitchesRequireStartedService(t *testing.T) {
	s := newAudioService()
	if err := s.SetSpeakerEnabled(false); err == nil {
		t.Fatal("SetSpeakerEnabled succeeded before Start")
	}
	if err := s.SetMicrophoneEnabled(false); err == nil {
		t.Fatal("SetMicrophoneEnabled succeeded before Start")
	}
}

func TestCloseRestoresSpeakerState(t *testing.T) {
	fs := newFakeConfigFS()
	mixer := &fakeMixer{}
	s := newTestAudioService(fs)
	s.mixer = mixer
	s.speakerCard = "hw:0,0"
	s.speakerOriginal = false
	s.speakerChanged = true
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if len(mixer.setCalls) != 1 || mixer.setCalls[0].card != "hw:0,0" || mixer.setCalls[0].enabled {
		t.Fatalf("speaker restore calls = %#v", mixer.setCalls)
	}
}

func TestParseGadgetControls(t *testing.T) {
	volume, minimum, maximum, err := parseGadgetControl("min=0,max=100,step=1\n: values=40\n")
	if err != nil || volume != 40 || minimum != 0 || maximum != 100 {
		t.Fatalf("parseGadgetControl() = %d, %d, %d, %v", volume, minimum, maximum, err)
	}
	muted, err := parseGadgetSwitch(": values=on\n")
	if err != nil || !muted {
		t.Fatalf("parseGadgetSwitch(on) = %t, %v", muted, err)
	}
	muted, err = parseGadgetSwitch(": values=off\n")
	if err != nil || muted {
		t.Fatalf("parseGadgetSwitch(off) = %t, %v", muted, err)
	}
}

func TestRenderAudioHasContent(t *testing.T) {
	frame := renderAudio(audioState{version: "0.1.0"})
	nonzero := 0
	for _, value := range frame {
		if value != 0 {
			nonzero++
		}
	}
	if nonzero == 0 {
		t.Fatal("renderAudio() returned a blank frame")
	}
}

func newTestAudioService(fs *fakeConfigFS) *audioService {
	s := newAudioService()
	s.fs = fs
	s.runtimeLockPath = lockPath
	s.acquireLock = func(string) (audioLock, error) { return fakeAudioLock{}, nil }
	s.pauseDaemon = func() (func() error, error) { return func() error { return nil }, nil }
	s.disconnectDelay = func() {}
	return s
}

type fakeAudioLock struct{}

func (fakeAudioLock) Close() error { return nil }

type fakeMixer struct {
	setCalls []struct {
		card    string
		enabled bool
	}
}

func (m *fakeMixer) speakerEnabled(string) (bool, error)         { return false, nil }
func (m *fakeMixer) speakerVolume(string) (int, int, int, error) { return 100, 0, 190, nil }
func (m *fakeMixer) setSpeakerVolume(string, int) error          { return nil }
func (m *fakeMixer) setSpeakerEnabled(card string, enabled bool) error {
	m.setCalls = append(m.setCalls, struct {
		card    string
		enabled bool
	}{card, enabled})
	return nil
}

type fakeConfigFS struct {
	files    map[string]bool
	data     map[string][]byte
	failOnce string
}

func newFakeConfigFS() *fakeConfigFS {
	return &fakeConfigFS{
		files: map[string]bool{
			gadgetRoot: true,
			udcPath:    true,
		},
		data: map[string][]byte{udcPath: []byte("dummy\n")},
	}
}

func (f *fakeConfigFS) fail(step string) error {
	if f.failOnce != step {
		return nil
	}
	f.failOnce = ""
	return errors.New("injected failure")
}

func (f *fakeConfigFS) stat(path string) (os.FileInfo, error) {
	step := "stat-root"
	switch path {
	case functionLink:
		step = "stat-link"
	case functionPath:
		step = "stat-function"
	}
	if err := f.fail(step); err != nil {
		return nil, err
	}
	if !f.files[path] {
		return nil, os.ErrNotExist
	}
	return fakeFileInfo{}, nil
}

func (f *fakeConfigFS) mkdir(path string, _ os.FileMode) error {
	step := "mkdir-function"
	if path == lockPath {
		step = "mkdir-lock"
	}
	if err := f.fail(step); err != nil {
		return err
	}
	f.files[path] = true
	return nil
}

func (f *fakeConfigFS) remove(path string) error {
	step := "remove-function"
	if path == functionLink {
		step = "remove-link"
	}
	if err := f.fail(step); err != nil {
		return err
	}
	if !f.files[path] {
		return os.ErrNotExist
	}
	delete(f.files, path)
	return nil
}

func (f *fakeConfigFS) symlink(_, newPath string) error {
	if err := f.fail("symlink"); err != nil {
		return err
	}
	f.files[newPath] = true
	return nil
}

func (f *fakeConfigFS) read(path string) ([]byte, error) {
	if err := f.fail("read-udc"); err != nil {
		return nil, err
	}
	return append([]byte(nil), f.data[path]...), nil
}

func (f *fakeConfigFS) write(path string, data []byte) error {
	step := "write-attr"
	if path == udcPath {
		switch string(data) {
		case "\n":
			step = "unbind"
		case "dummy\n":
			step = "rebind"
		}
	}
	if f.failOnce == "restore" && step == "rebind" {
		f.failOnce = ""
		return errors.New("injected failure")
	}
	if err := f.fail(step); err != nil {
		return err
	}
	f.data[path] = append([]byte(nil), data...)
	return nil
}

type fakeFileInfo struct{}

func (fakeFileInfo) Name() string       { return filepath.Base("fake") }
func (fakeFileInfo) Size() int64        { return 0 }
func (fakeFileInfo) Mode() os.FileMode  { return 0 }
func (fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (fakeFileInfo) IsDir() bool        { return true }
func (fakeFileInfo) Sys() any           { return nil }
