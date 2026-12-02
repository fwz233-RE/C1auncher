package main

import (
	"context"
	"errors"
	"math"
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
	s := newTestAudioService(t, fs)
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
			s := newTestAudioService(t, fs)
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
	s := newTestAudioService(t, fs)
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
	s := newTestAudioService(t, fs)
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
		if bridge.isEnabled() {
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
	s := newTestAudioService(t, fs)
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

func TestCloseBeforeVolumeInitDoesNotOverwriteSavedVolume(t *testing.T) {
	fs := newFakeConfigFS()
	s := newTestAudioService(t, fs)
	if err := saveVolume(s.volumeSettingsPath, 65); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	got, ok := loadSavedVolume(s.volumeSettingsPath)
	if !ok || got != 65 {
		t.Fatalf("saved volume after uninitialized Close = (%d, %t), want (65, true)", got, ok)
	}
}

func TestSystemGadgetMixerResolvesControlsAndUsesNumidPrefix(t *testing.T) {
	var calls [][]string
	controlsCalls := 0
	m := &systemGadgetMixer{
		run: func(args ...string) ([]byte, error) {
			calls = append(calls, append([]string(nil), args...))
			if len(args) == 3 && args[2] == "controls" {
				controlsCalls++
				return []byte(strings.Join([]string{
					"numid=1,iface=MIXER,name='Capture Pitch 1000000'",
					"numid=2,iface=MIXER,name='PCM Playback Switch'",
					"numid=3,iface=MIXER,name='PCM Playback Volume'",
					"numid=4,iface=MIXER,name='PCM Capture Switch',subdevice=1",
					"numid=5,iface=MIXER,name='PCM Capture Volume',subdevice=1",
				}, "\n")), nil
			}
			if len(args) >= 4 && args[2] == "cget" {
				switch args[3] {
				case "numid=2":
					return []byte(": values=on\n"), nil
				case "numid=3":
					return []byte("min=0,max=200,step=1\n: values=150\n"), nil
				case "numid=4":
					return []byte(": values=off\n"), nil
				case "numid=5":
					return []byte("min=0,max=256,step=1\n: values=128\n"), nil
				default:
					return nil, errors.New("unexpected selector: " + args[3])
				}
			}
			if len(args) >= 5 && args[3] == "cset" && args[4] == "numid=5" {
				return nil, nil
			}
			return nil, errors.New("unexpected amixer args: " + strings.Join(args, " "))
		},
	}

	val, min, max, err := m.captureVolume("hw:UAC1Gadget,0")
	if err != nil || val != 128 || min != 0 || max != 256 {
		t.Fatalf("captureVolume() = %d, %d, %d, %v", val, min, max, err)
	}
	muted, err := m.captureMuted("hw:UAC1Gadget,0")
	if err != nil || !muted {
		t.Fatalf("captureMuted() = %t, %v", muted, err)
	}
	pvol, pmin, pmax, err := m.playbackVolume("hw:UAC1Gadget,0")
	if err != nil || pvol != 150 || pmin != 0 || pmax != 200 {
		t.Fatalf("playbackVolume() = %d, %d, %d, %v", pvol, pmin, pmax, err)
	}
	pmuted, err := m.playbackMuted("hw:UAC1Gadget,0")
	if err != nil || pmuted {
		t.Fatalf("playbackMuted() = %t, %v", pmuted, err)
	}
	if err := m.setCaptureVolume("hw:UAC1Gadget,0", 200); err != nil {
		t.Fatalf("setCaptureVolume() = %v", err)
	}
	if controlsCalls != 1 {
		t.Fatalf("controls called %d times, want 1 cached call", controlsCalls)
	}
}

func TestSystemGadgetMixerReadSnapshotSingleCall(t *testing.T) {
	calls := 0
	m := &systemGadgetMixer{
		run: func(args ...string) ([]byte, error) {
			calls++
			if len(args) != 3 || args[2] != "contents" {
				return nil, errors.New("expected amixer contents")
			}
			return []byte(strings.Join([]string{
				"numid=1,iface=MIXER,name='PCM Playback Switch'",
				"  ; type=BOOLEAN,access=rw------,values=1",
				"  : values=off",
				"numid=2,iface=MIXER,name='PCM Playback Volume'",
				"  ; type=INTEGER,access=rw---R--,values=1,min=0,max=200,step=0",
				"  : values=120",
				"numid=3,iface=MIXER,name='PCM Capture Switch',subdevice=1",
				"  ; type=BOOLEAN,access=rw------,values=1",
				"  : values=on",
				"numid=4,iface=MIXER,name='PCM Capture Volume',subdevice=1",
				"  ; type=INTEGER,access=rw---R--,values=1,min=0,max=100,step=0",
				"  : values=75",
			}, "\n")), nil
		},
	}
	snap, err := m.readSnapshot("hw:UAC1Gadget,0")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("amixer calls = %d, want 1", calls)
	}
	if !snap.captureVolumeOK || snap.captureVolume != 75 || snap.captureMin != 0 || snap.captureMax != 100 {
		t.Fatalf("unexpected capture volume snapshot: %+v", snap)
	}
	if !snap.captureMutedOK || snap.captureMuted {
		t.Fatalf("unexpected capture mute snapshot: %+v", snap)
	}
	if !snap.playbackVolumeOK || snap.playbackVolume != 120 || snap.playbackMin != 0 || snap.playbackMax != 200 {
		t.Fatalf("unexpected playback volume snapshot: %+v", snap)
	}
	if !snap.playbackMutedOK || !snap.playbackMuted {
		t.Fatalf("unexpected playback mute snapshot: %+v", snap)
	}
}

func TestSyncHostControlsAndVolumePersistence(t *testing.T) {
	fs := newFakeConfigFS()
	mixer := &fakeMixer{volume: volumeToRaw(81, 0, 190)}
	gadget := &fakeGadgetMixer{
		capVal:  200,
		capMin:  0,
		capMax:  200,
		playVal: 50,
		playMin: 0,
		playMax: 100,
	}
	s := newTestAudioService(t, fs)
	s.mixer = mixer
	s.gadgetMixer = gadget
	s.speakerCard = "hw:halley6,0"
	s.gadgetCard = "hw:UAC1Gadget,0"
	s.speakerVolumeMinimum = 0
	s.speakerVolumeMaximum = 190
	s.speakerVolumeOriginal = 100
	s.speakerPercent = 81
	s.speakerVolumeCurrent = volumeToRaw(81, 0, 190)
	s.volumeInitialized = true
	s.speakerUserEnabled = true
	s.speakerAppliedEnabled = true
	s.speakerAppliedKnown = true
	s.bridges = []*audioBridge{
		newAudioBridge(context.Background(), "computer playback", "source", "destination"),
		newAudioBridge(context.Background(), "microphone capture", "source", "destination"),
	}

	// First sync aligns UAC control to 81% instead of overwriting saved volume with 100%.
	s.syncHostControls()
	if got, _ := s.speakerVolumePercent(); got != 81 {
		t.Fatalf("percent after initial sync = %d, want 81", got)
	}
	if gadget.capVal != 162 {
		t.Fatalf("initial host UAC capture volume = %d, want 162", gadget.capVal)
	}
	if len(mixer.setCalls) != 0 {
		t.Fatalf("unexpected redundant Speaker Enable calls: %#v", mixer.setCalls)
	}

	// Windows changes playback volume to 50% (100/200).
	gadget.capVal = 100
	s.syncHostControls()
	if got, _ := s.speakerVolumePercent(); got != 50 {
		t.Fatalf("percent after host change = %d, want 50", got)
	}
	if mixer.volume != volumeToRaw(50, 0, 190) {
		t.Fatalf("physical DAC volume = %d, want %d", mixer.volume, volumeToRaw(50, 0, 190))
	}

	// Windows mutes playback: physical DAC drops to 0, but saved percent stays 50.
	gadget.capMuted = true
	s.syncHostControls()
	if mixer.volume != 0 {
		t.Fatalf("muted physical DAC = %d, want 0", mixer.volume)
	}
	if spkMuted, _ := s.mutedStates(); !spkMuted {
		t.Fatal("speakerMuted = false, want true")
	}
	if got, _ := s.speakerVolumePercent(); got != 50 {
		t.Fatalf("percent while muted = %d, want 50", got)
	}

	// Even if speaker control fails, mic gain still syncs independently.
	gadget.capErr = errors.New("capture unavailable")
	gadget.playVal = 25
	gadget.playMuted = false
	s.syncHostControls()
	s.bridges[1].mu.Lock()
	micGain := s.bridges[1].gain
	s.bridges[1].mu.Unlock()
	if math.Abs(micGain-0.25) > 0.001 {
		t.Fatalf("mic gain = %v, want 0.25", micGain)
	}

	// Closing while muted saves 50 (not 0) and restores original DAC volume (100).
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	saved, ok := loadSavedVolume(s.volumeSettingsPath)
	if !ok || saved != 50 {
		t.Fatalf("saved volume after muted Close = (%d, %t), want (50, true)", saved, ok)
	}
	if mixer.volume != 100 {
		t.Fatalf("restored DAC volume = %d, want 100", mixer.volume)
	}
}

func TestAdjustSpeakerVolumeStepFiveAndScaleToHost(t *testing.T) {
	fs := newFakeConfigFS()
	mixer := &fakeMixer{volume: volumeToRaw(81, 0, 190)}
	gadget := &fakeGadgetMixer{capVal: 207, capMin: 0, capMax: 256}
	s := newTestAudioService(t, fs)
	s.mixer = mixer
	s.gadgetMixer = gadget
	s.speakerCard = "hw:halley6,0"
	s.gadgetCard = "hw:UAC1Gadget,0"
	s.speakerVolumeMinimum = 0
	s.speakerVolumeMaximum = 190
	s.speakerVolumeOriginal = 100
	s.speakerPercent = 81
	s.speakerVolumeCurrent = volumeToRaw(81, 0, 190)
	s.volumeInitialized = true
	s.hostPlaybackKnown = true
	s.hostPlaybackMin = 0
	s.hostPlaybackMax = 256
	s.hostPlaybackRaw = 207

	if err := s.adjustSpeakerVolume(volumeStep); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.speakerVolumePercent(); got != 86 {
		t.Fatalf("percent after +5 = %d, want 86", got)
	}
	wantHost := volumeToRaw(86, 0, 256)
	if gadget.capVal != wantHost {
		t.Fatalf("host UAC capture volume = %d, want %d", gadget.capVal, wantHost)
	}
	if err := s.adjustSpeakerVolume(-volumeStep); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.speakerVolumePercent(); got != 81 {
		t.Fatalf("percent after -5 = %d, want 81", got)
	}
}

func TestParseGadgetControls(t *testing.T) {
	volume, minimum, maximum, err := parseGadgetControl("min=0,max=100,step=1\n: values=40\n")
	if err != nil || volume != 40 || minimum != 0 || maximum != 100 {
		t.Fatalf("parseGadgetControl() = %d, %d, %d, %v", volume, minimum, maximum, err)
	}
	enabled, err := parseGadgetSwitch(": values=on\n")
	if err != nil || !enabled {
		t.Fatalf("parseGadgetSwitch(on) = %t, %v", enabled, err)
	}
	enabled, err = parseGadgetSwitch(": values=off\n")
	if err != nil || enabled {
		t.Fatalf("parseGadgetSwitch(off) = %t, %v", enabled, err)
	}
}

func TestRenderAudioHasContentAndMute(t *testing.T) {
	normal := renderAudio(audioState{version: "dev", speakerOn: true, microphoneOn: true, speakerVolume: 81})
	muted := renderAudio(audioState{version: "0.2.34", speakerOn: true, speakerMuted: true, microphoneOn: true, microphoneMuted: true, speakerVolume: 81})
	nonzero := 0
	for _, value := range normal {
		if value != 0 {
			nonzero++
		}
	}
	if nonzero == 0 {
		t.Fatal("renderAudio() returned a blank frame")
	}
	if normal == muted {
		t.Fatal("renderAudio() did not reflect muted state")
	}
}

func newTestAudioService(t *testing.T, fs *fakeConfigFS) *audioService {
	t.Helper()
	s := newAudioService()
	s.fs = fs
	s.runtimeLockPath = lockPath
	s.volumeSettingsPath = filepath.Join(t.TempDir(), "volume.json")
	s.acquireLock = func(string) (audioLock, error) { return fakeAudioLock{}, nil }
	s.pauseDaemon = func() (func() error, error) { return func() error { return nil }, nil }
	s.disconnectDelay = func() {}
	return s
}

type fakeAudioLock struct{}

func (fakeAudioLock) Close() error { return nil }

type fakeMixer struct {
	volume   int
	setCalls []struct {
		card    string
		enabled bool
	}
}

func (m *fakeMixer) speakerEnabled(string) (bool, error) { return false, nil }
func (m *fakeMixer) speakerVolume(string) (int, int, int, error) {
	if m.volume == 0 {
		return 100, 0, 190, nil
	}
	return m.volume, 0, 190, nil
}
func (m *fakeMixer) setSpeakerVolume(_ string, value int) error {
	m.volume = value
	return nil
}
func (m *fakeMixer) setSpeakerEnabled(card string, enabled bool) error {
	m.setCalls = append(m.setCalls, struct {
		card    string
		enabled bool
	}{card, enabled})
	return nil
}

type fakeGadgetMixer struct {
	playVal, playMin, playMax int
	playMuted                 bool
	playErr                   error
	capVal, capMin, capMax    int
	capMuted                  bool
	capErr                    error
}

func (m *fakeGadgetMixer) playbackVolume(string) (int, int, int, error) {
	return m.playVal, m.playMin, m.playMax, m.playErr
}
func (m *fakeGadgetMixer) setPlaybackVolume(_ string, value int) error {
	if m.playErr != nil {
		return m.playErr
	}
	m.playVal = value
	return nil
}
func (m *fakeGadgetMixer) playbackMuted(string) (bool, error) {
	return m.playMuted, m.playErr
}
func (m *fakeGadgetMixer) captureVolume(string) (int, int, int, error) {
	return m.capVal, m.capMin, m.capMax, m.capErr
}
func (m *fakeGadgetMixer) setCaptureVolume(_ string, value int) error {
	if m.capErr != nil {
		return m.capErr
	}
	m.capVal = value
	return nil
}
func (m *fakeGadgetMixer) captureMuted(string) (bool, error) {
	return m.capMuted, m.capErr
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
