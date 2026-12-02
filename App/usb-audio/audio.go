package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	gadgetRoot                 = "/sys/kernel/config/usb_gadget/demo"
	udcPath                    = gadgetRoot + "/UDC"
	configPath                 = gadgetRoot + "/configs/c.1"
	functionPath               = gadgetRoot + "/functions/uac1.c1audio"
	functionLink               = configPath + "/uac1.c1audio"
	lockPath                   = "/tmp/c1usb-audio.lock"
	cardsPath                  = "/proc/asound/cards"
	volumeSettingsDefaultPath  = "/storage/c1/usb-audio/volume.json"
	defaultSpeakerVolume       = 81
	physicalCardFallback       = 0
	sampleRate                 = "48000"
	channels                   = "2"
	sampleFormat               = "S16_LE"
	alsaPeriodTime             = "20000"
	alsaBufferTime             = "200000"
	volumeControl              = "DAC"
	volumeStep                 = 5
	bridgeBlockBytes           = 3840
	bridgeQueueBlocks          = 8
)

var cardLine = regexp.MustCompile(`^\s*(\d+)\s+\[([^]]+)\]`)
var speakerValue = regexp.MustCompile(`(?m)Playback \[(on|off)\]`)
var volumeLimits = regexp.MustCompile(`(?m)Limits: Playback (\d+) - (\d+)`)
var volumeCurrent = regexp.MustCompile(`(?m)Mono: Playback (\d+) \[`)
var controlValue = regexp.MustCompile(`(?m): values=(-?\d+)`)
var controlLimits = regexp.MustCompile(`min=(-?\d+),max=(-?\d+)`)

type audioCard struct {
	index int
	name  string
}

type configFS interface {
	stat(string) (os.FileInfo, error)
	mkdir(string, os.FileMode) error
	remove(string) error
	symlink(string, string) error
	read(string) ([]byte, error)
	write(string, []byte) error
}

type audioLock interface{ Close() error }
type audioLockAcquirer func(string) (audioLock, error)
type osConfigFS struct{}

func (osConfigFS) stat(path string) (os.FileInfo, error)     { return os.Lstat(path) }
func (osConfigFS) mkdir(path string, mode os.FileMode) error { return os.Mkdir(path, mode) }
func (osConfigFS) remove(path string) error                  { return os.Remove(path) }
func (osConfigFS) symlink(oldPath, newPath string) error {
	return exec.Command("/bin/ln", "-s", oldPath, newPath).Run()
}
func (osConfigFS) read(path string) ([]byte, error) { return os.ReadFile(path) }
func (osConfigFS) write(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	written, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	if written != len(data) {
		return fmt.Errorf("short write: wrote %d of %d bytes", written, len(data))
	}
	return closeErr
}

type speakerMixer interface {
	speakerEnabled(card string) (bool, error)
	setSpeakerEnabled(card string, enabled bool) error
	speakerVolume(card string) (current, minimum, maximum int, err error)
	setSpeakerVolume(card string, value int) error
}

type gadgetPlaybackMixer interface {
	playbackVolume(card string) (current, minimum, maximum int, err error)
	setPlaybackVolume(card string, value int) error
	playbackMuted(card string) (bool, error)
	captureVolume(card string) (current, minimum, maximum int, err error)
	setCaptureVolume(card string, value int) error
	captureMuted(card string) (bool, error)
}

type systemSpeakerMixer struct{}

func (systemSpeakerMixer) speakerEnabled(card string) (bool, error) {
	index, err := cardIndex(card)
	if err != nil {
		return false, err
	}
	output, err := exec.Command("/usr/bin/amixer", "-c", index, "sget", "Speaker Enable").CombinedOutput()
	if err != nil {
		return false, fmt.Errorf("read Speaker Enable: %w: %s", err, strings.TrimSpace(string(output)))
	}
	match := speakerValue.FindStringSubmatch(string(output))
	if len(match) != 2 {
		return false, errors.New("read Speaker Enable: mixer output did not contain a boolean value")
	}
	return match[1] == "on", nil
}

func (systemSpeakerMixer) setSpeakerEnabled(card string, enabled bool) error {
	index, err := cardIndex(card)
	if err != nil {
		return err
	}
	value := "off"
	if enabled {
		value = "on"
	}
	output, err := exec.Command("/usr/bin/amixer", "-c", index, "sset", "Speaker Enable", value).CombinedOutput()
	if err != nil {
		return fmt.Errorf("set Speaker Enable to %s: %w: %s", value, err, strings.TrimSpace(string(output)))
	}
	return nil
}

func (systemSpeakerMixer) speakerVolume(card string) (int, int, int, error) {
	index, err := cardIndex(card)
	if err != nil {
		return 0, 0, 0, err
	}
	output, err := exec.Command("/usr/bin/amixer", "-c", index, "sget", volumeControl).CombinedOutput()
	if err != nil {
		return 0, 0, 0, fmt.Errorf("read DAC volume: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return parseSpeakerVolume(string(output))
}

func parseSpeakerVolume(output string) (current, minimum, maximum int, err error) {
	limits := volumeLimits.FindStringSubmatch(output)
	value := volumeCurrent.FindStringSubmatch(output)
	if len(limits) != 3 || len(value) != 2 {
		return 0, 0, 0, errors.New("DAC mixer output has no playback volume or range")
	}
	current, _ = strconv.Atoi(value[1])
	minimum, _ = strconv.Atoi(limits[1])
	maximum, _ = strconv.Atoi(limits[2])
	if maximum <= minimum {
		return 0, 0, 0, errors.New("invalid DAC playback volume range")
	}
	return current, minimum, maximum, nil
}

func (systemSpeakerMixer) setSpeakerVolume(card string, value int) error {
	index, err := cardIndex(card)
	if err != nil {
		return err
	}
	output, err := exec.Command("/usr/bin/amixer", "-c", index, "-q", "sset", volumeControl, strconv.Itoa(value)).CombinedOutput()
	if err != nil {
		return fmt.Errorf("set DAC volume: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

type systemGadgetMixer struct{}

func gadgetControl(card, selector string) (string, error) {
	index, err := cardIndex(card)
	if err != nil {
		return "", err
	}
	output, err := exec.Command("/usr/bin/amixer", "-c", index, "cget", selector).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("read UAC control %s: %w: %s", selector, err, strings.TrimSpace(string(output)))
	}
	return string(output), nil
}

func gadgetControlName(card, name string) (string, error) {
	return gadgetControl(card, "name="+name)
}

func parseGadgetControl(output string) (value, minimum, maximum int, err error) {
	values := controlValue.FindStringSubmatch(output)
	limits := controlLimits.FindStringSubmatch(output)
	if len(values) != 2 {
		return 0, 0, 0, errors.New("UAC control has no value")
	}
	value, err = strconv.Atoi(values[1])
	if err != nil {
		return 0, 0, 0, err
	}
	if len(limits) == 3 {
		minimum, _ = strconv.Atoi(limits[1])
		maximum, _ = strconv.Atoi(limits[2])
	} else {
		minimum, maximum = 0, 1
	}
	return value, minimum, maximum, nil
}

func (m systemGadgetMixer) playbackVolume(card string) (int, int, int, error) {
	output, err := gadgetControlName(card, "PCM Playback Volume")
	if err != nil {
		output, err = gadgetControl(card, "2")
	}
	if err != nil {
		return 0, 0, 0, err
	}
	return parseGadgetControl(output)
}
func (m systemGadgetMixer) setPlaybackVolume(card string, value int) error {
	if err := m.set(card, "PCM Playback Volume", value); err == nil {
		return nil
	}
	return m.setNumid(card, "2", value)
}
var controlSwitch = regexp.MustCompile(`(?m): values=(on|off|[01])`)

func parseGadgetSwitch(output string) (bool, error) {
	match := controlSwitch.FindStringSubmatch(output)
	if len(match) != 2 {
		return false, errors.New("UAC switch has no value")
	}
	return match[1] == "on" || match[1] == "1", nil
}

func (m systemGadgetMixer) playbackMuted(card string) (bool, error) {
	output, err := gadgetControlName(card, "PCM Playback Switch")
	if err != nil {
		output, err = gadgetControl(card, "1")
	}
	if err != nil {
		return false, err
	}
	enabled, err := parseGadgetSwitch(output)
	return !enabled, err
}
func (m systemGadgetMixer) captureVolume(card string) (int, int, int, error) {
	output, err := gadgetControlName(card, "PCM Capture Volume")
	if err != nil {
		output, err = gadgetControl(card, "4")
	}
	if err != nil {
		return 0, 0, 0, err
	}
	return parseGadgetControl(output)
}
func (m systemGadgetMixer) setCaptureVolume(card string, value int) error {
	if err := m.set(card, "PCM Capture Volume", value); err == nil {
		return nil
	}
	return m.setNumid(card, "4", value)
}
func (m systemGadgetMixer) captureMuted(card string) (bool, error) {
	output, err := gadgetControlName(card, "PCM Capture Switch")
	if err != nil {
		output, err = gadgetControl(card, "3")
	}
	if err != nil {
		return false, err
	}
	enabled, err := parseGadgetSwitch(output)
	return !enabled, err
}
func (m systemGadgetMixer) set(card, name string, value int) error {
	index, err := cardIndex(card)
	if err != nil {
		return err
	}
	output, err := exec.Command("/usr/bin/amixer", "-c", index, "-q", "cset", "name="+name, strconv.Itoa(value)).CombinedOutput()
	if err != nil {
		return fmt.Errorf("set UAC control %s: %w: %s", name, err, strings.TrimSpace(string(output)))
	}
	return nil
}
func (m systemGadgetMixer) setNumid(card, numid string, value int) error {
	index, err := cardIndex(card)
	if err != nil {
		return err
	}
	output, err := exec.Command("/usr/bin/amixer", "-c", index, "-q", "cset", "numid="+numid, strconv.Itoa(value)).CombinedOutput()
	if err != nil {
		return fmt.Errorf("set UAC control numid %s: %w: %s", numid, err, strings.TrimSpace(string(output)))
	}
	return nil
}

func cardIndex(card string) (string, error) {
	if !strings.HasPrefix(card, "hw:") {
		return "", fmt.Errorf("invalid ALSA card %q", card)
	}
	value := strings.TrimPrefix(card, "hw:")
	value = strings.SplitN(value, ",", 2)[0]
	if value == "" {
		return "", fmt.Errorf("invalid ALSA card %q", card)
	}
	return value, nil
}

type audioService struct {
	mu sync.Mutex
	physicalCard, gadgetCard, originalUDC, controller string
	changed, gadgetBound, linkCreated, functionCreated, lockCreated bool
	pauseDaemon func() (func() error, error)
	resumeDaemon func() error
	disconnectDelay func()
	audioLock audioLock
	acquireLock audioLockAcquirer
	speakerCard string
	speakerOriginal, speakerChanged bool
	speakerVolumeCurrent, speakerVolumeMinimum, speakerVolumeMaximum, speakerVolumeOriginal int
	speakerDeviceVolume, speakerPercent int
	speakerVolumeChanged bool
	volumeSettingsPath string
	speakerUserEnabled, hostPlaybackMuted, hostPlaybackKnown bool
	hostPlaybackVolume int
	closed bool
	bridges []*audioBridge
	fs configFS
	mixer speakerMixer
	gadgetMixer gadgetPlaybackMixer
	controlCancel context.CancelFunc
	controlDone chan struct{}
	runtimeLockPath string
}

func newAudioService() *audioService {
	return &audioService{fs: osConfigFS{}, mixer: systemSpeakerMixer{}, gadgetMixer: systemGadgetMixer{}, runtimeLockPath: lockPath, volumeSettingsPath: volumeSettingsDefaultPath, acquireLock: acquireAudioLock, pauseDaemon: pauseUDCDaemons, disconnectDelay: func() { time.Sleep(time.Second) }}
}

func (s *audioService) Start(ctx context.Context) error {
	if err := s.prepareGadget(); err != nil { return s.fail(err) }
	physical, gadget, err := waitForCards(ctx, 6*time.Second)
	if err != nil { return s.fail(err) }
	s.physicalCard, s.gadgetCard = physical, gadget
	volume, min, max, err := s.mixer.speakerVolume(physical)
	if err != nil { return s.fail(fmt.Errorf("inspect physical speaker volume: %w", err)) }
	s.speakerCard, s.speakerVolumeMinimum, s.speakerVolumeMaximum, s.speakerVolumeOriginal = physical, min, max, volume
	volumePercent, saved := loadSavedVolume(s.volumeSettingsPath)
	if !saved {
		volumePercent = defaultSpeakerVolume
	}
	s.speakerPercent = clampVolume(volumePercent, 0, 100)
	s.speakerVolumeCurrent = volumeToRaw(s.speakerPercent, min, max)
	s.speakerDeviceVolume = s.speakerVolumeCurrent
	if s.speakerVolumeCurrent != volume {
		s.speakerVolumeChanged = true
		if err := s.mixer.setSpeakerVolume(physical, s.speakerVolumeCurrent); err != nil {
			return s.fail(fmt.Errorf("apply saved speaker volume: %w", err))
		}
	}
	speakerOn, err := s.mixer.speakerEnabled(physical)
	if err != nil { return s.fail(fmt.Errorf("inspect physical speaker: %w", err)) }
	s.speakerOriginal, s.speakerUserEnabled = speakerOn, true
	if !speakerOn { s.speakerChanged = true; if err := s.mixer.setSpeakerEnabled(physical, true); err != nil { return s.fail(fmt.Errorf("enable physical speaker: %w", err)) } }
	// Both controls start logically enabled. The microphone bridge never closes the
	// physical capture PCM when Windows leaves its recording endpoint idle.
	s.bridges = []*audioBridge{newAudioBridge(ctx, "computer playback", gadget, physical), newAudioBridge(ctx, "microphone capture", physical, gadget)}
	for _, bridge := range s.bridges { if err := bridge.Start(); err != nil { return s.fail(fmt.Errorf("start %s bridge: %w", bridge.name, err)) } }
	controlCtx, cancel := context.WithCancel(ctx)
	s.mu.Lock(); s.controlCancel, s.controlDone = cancel, make(chan struct{}); s.mu.Unlock()
	go s.monitorHostControls(controlCtx)
	return nil
}

func (s *audioService) SetSpeakerEnabled(enabled bool) error {
	s.mu.Lock()
	if s.closed { s.mu.Unlock(); return errors.New("audio service is closed") }
	bridge, card, mixer := s.bridgeLocked(0), s.speakerCard, s.mixer
	original := s.speakerOriginal
	s.speakerUserEnabled = enabled
	s.speakerChanged = enabled != original
	s.mu.Unlock()
	if bridge == nil || card == "" || mixer == nil { return errors.New("audio service is not started") }
	if err := mixer.setSpeakerEnabled(card, enabled); err != nil { return fmt.Errorf("set physical speaker: %w", err) }
	if enabled { return bridge.Enable() }
	return bridge.Disable()
}

func clampVolume(value, minimum, maximum int) int { if value < minimum { return minimum }; if value > maximum { return maximum }; return value }

func volumeToRaw(percent, minimum, maximum int) int {
	percent = clampVolume(percent, 0, 100)
	return minimum + int(math.Round(float64(maximum-minimum)*float64(percent)/100))
}

func rawToVolumePercent(value, minimum, maximum int) int {
	if maximum <= minimum {
		return 0
	}
	return clampVolume(int(math.Round(float64(value-minimum)*100/float64(maximum-minimum))), 0, 100)
}

type savedVolumeSettings struct {
	Volume int `json:"volume"`
}

func loadSavedVolume(path string) (int, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	var settings savedVolumeSettings
	if json.Unmarshal(data, &settings) != nil || settings.Volume < 0 || settings.Volume > 100 {
		return 0, false
	}
	return settings.Volume, true
}

func saveVolume(path string, percent int) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(savedVolumeSettings{Volume: clampVolume(percent, 0, 100)})
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

func (s *audioService) speakerVolumePercent() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.speakerCard == "" || s.speakerVolumeMaximum <= s.speakerVolumeMinimum {
		return 0, errors.New("audio service is not started")
	}
	return s.speakerPercent, nil
}

func (s *audioService) speakerVolume() (int, int, int, error) {
	s.mu.Lock(); defer s.mu.Unlock()
	if s.closed || s.speakerCard == "" || s.speakerVolumeMaximum <= s.speakerVolumeMinimum { return 0, 0, 0, errors.New("audio service is not started") }
	return s.speakerVolumeCurrent, s.speakerVolumeMinimum, s.speakerVolumeMaximum, nil
}

func (s *audioService) adjustSpeakerVolume(percent int) error {
	s.mu.Lock()
	if s.closed || s.speakerCard == "" || s.mixer == nil || s.speakerVolumeMaximum <= s.speakerVolumeMinimum { s.mu.Unlock(); return errors.New("audio service is not started") }
	card, mixer := s.speakerCard, s.mixer
	current, min, max, currentPercent := s.speakerDeviceVolume, s.speakerVolumeMinimum, s.speakerVolumeMaximum, s.speakerPercent
	hostKnown, hostVolume, gadget := s.hostPlaybackKnown, s.hostPlaybackVolume, s.gadgetMixer
	s.mu.Unlock()
	if hostKnown && gadget != nil {
		nextHost := clampVolume(hostVolume+percent, 0, 100)
		if nextHost != hostVolume {
			if err := gadget.setCaptureVolume(s.gadgetCard, nextHost); err == nil { return nil }
		}
	}
	nextPercent := clampVolume(currentPercent+percent, 0, 100)
	next := volumeToRaw(nextPercent, min, max)
	if next == current { return nil }
	if err := mixer.setSpeakerVolume(card, next); err != nil { return fmt.Errorf("set speaker volume: %w", err) }
	s.mu.Lock()
	s.speakerDeviceVolume, s.speakerVolumeCurrent, s.speakerPercent = next, next, nextPercent
	s.speakerVolumeChanged = next != s.speakerVolumeOriginal
	s.mu.Unlock()
	return nil
}

func (s *audioService) SetMicrophoneEnabled(enabled bool) error {
	s.mu.Lock(); if s.closed { s.mu.Unlock(); return errors.New("audio service is closed") }; bridge := s.bridgeLocked(1); s.mu.Unlock()
	if bridge == nil { return errors.New("audio service is not started") }
	if enabled { return bridge.Enable() }; return bridge.Disable()
}
func (s *audioService) bridgeLocked(index int) *audioBridge { if index < 0 || index >= len(s.bridges) { return nil }; return s.bridges[index] }
func (s *audioService) usbConnected() bool {
	s.mu.Lock()
	controller := s.controller
	s.mu.Unlock()
	if controller == "" {
		controller = "13500000.otg"
	}
	data, err := os.ReadFile("/sys/class/udc/" + controller + "/state")
	return err == nil && strings.TrimSpace(string(data)) == "configured"
}
func (s *audioService) healthError() error { s.mu.Lock(); bridges := append([]*audioBridge(nil), s.bridges...); s.mu.Unlock(); for _, b := range bridges { if err := b.healthError(); err != nil { return err } }; return nil }
func (s *audioService) enabledStates() (bool, bool) { s.mu.Lock(); defer s.mu.Unlock(); var a, b bool; for i, out := range []*bool{&a, &b} { if bridge := s.bridgeLocked(i); bridge != nil { bridge.mu.Lock(); *out = bridge.enabled; bridge.mu.Unlock() } }; return a, b }
func (s *audioService) fail(err error) error { if closeErr := s.Close(); closeErr != nil { return errors.Join(err, closeErr) }; return err }

func (s *audioService) monitorHostControls(ctx context.Context) {
	defer func() { s.mu.Lock(); done := s.controlDone; s.controlDone = nil; s.mu.Unlock(); if done != nil { close(done) } }()
	ticker := time.NewTicker(250 * time.Millisecond); defer ticker.Stop()
	for { select { case <-ctx.Done(): return; case <-ticker.C: s.syncHostControls() } }
}
func (s *audioService) syncHostControls() {
	s.mu.Lock()
	if s.closed || s.gadgetMixer == nil || s.gadgetCard == "" {
		s.mu.Unlock()
		return
	}
	mixer, card := s.gadgetMixer, s.gadgetCard
	speakerUser := s.speakerUserEnabled
	base, deviceVolume, min, physicalCard := s.speakerVolumeCurrent, s.speakerDeviceVolume, s.speakerVolumeMinimum, s.speakerCard
	speakerMixer := s.mixer
	mic := s.bridgeLocked(1)
	s.mu.Unlock()

	playback, pmin, pmax, volumeErr := mixer.captureVolume(card)
	muted, muteErr := mixer.captureMuted(card)
	if volumeErr == nil && pmax > pmin {
		playback = clampVolume(playback, pmin, pmax)
		playback = (playback - pmin) * 100 / (pmax - pmin)
	} else {
		return
	}
	if muteErr != nil {
		return
	}
	micVolume, micMin, micMax, micVolumeErr := mixer.playbackVolume(card)
	micMuted, micMuteErr := mixer.playbackMuted(card)
	if mic != nil && micVolumeErr == nil && micMuteErr == nil && micMax > micMin {
		micVolume = clampVolume(micVolume, micMin, micMax)
		gain := float64(micVolume-micMin) / float64(micMax-micMin)
		if micMuted {
			gain = 0
		}
		mic.SetGain(gain)
	}
	effective := min + int(math.Round(float64(deviceVolume-min)*float64(playback)/100))
	if muted {
		effective = min
	}
	if effective != base && speakerMixer != nil {
		if speakerMixer.setSpeakerVolume(physicalCard, effective) == nil {
			base = effective
		}
	}
	if speakerMixer != nil {
		if err := speakerMixer.setSpeakerEnabled(physicalCard, speakerUser); err != nil {
			log.Printf("host playback mute sync failed: %v", err)
		}
	}
	s.mu.Lock()
	s.speakerVolumeCurrent, s.speakerPercent, s.hostPlaybackVolume, s.hostPlaybackMuted, s.hostPlaybackKnown = base, rawToVolumePercent(base, s.speakerVolumeMinimum, s.speakerVolumeMaximum), playback, muted, true
	if base != s.speakerVolumeOriginal || muted {
		s.speakerVolumeChanged = true
	}
	s.mu.Unlock()
}

func (s *audioService) prepareGadget() error {
	if s.fs == nil { s.fs = osConfigFS{} }; if s.mixer == nil { s.mixer = systemSpeakerMixer{} }; if s.gadgetMixer == nil { s.gadgetMixer = systemGadgetMixer{} }; if s.runtimeLockPath == "" { s.runtimeLockPath = lockPath }; if s.acquireLock == nil { s.acquireLock = acquireAudioLock }; if s.pauseDaemon == nil { s.pauseDaemon = pauseUDCDaemons }
	lock, err := s.acquireLock(s.runtimeLockPath); if err != nil { return fmt.Errorf("another USB Audio instance owns the gadget, or lock is unavailable: %w", err) }; s.audioLock, s.lockCreated = lock, true
	resume, err := s.pauseDaemon(); if err != nil { return fmt.Errorf("stop USB daemon: %w", err) }; s.resumeDaemon = resume
	if _, err := s.fs.stat(gadgetRoot); err != nil { return fmt.Errorf("existing USB gadget is unavailable: %w", err) }
	data, err := s.fs.read(udcPath); if err != nil { return fmt.Errorf("read UDC: %w", err) }; s.originalUDC = strings.TrimSpace(string(data)); controller := s.originalUDC; if controller == "" { controller = "13500000.otg"; if _, err := s.fs.stat("/sys/class/udc/"+controller); err != nil { return fmt.Errorf("USB controller unavailable: %w", err) } }; s.controller = controller
	if s.originalUDC != "" { if err := writeConfigFS(s.fs, udcPath, ""); err != nil { return fmt.Errorf("unbind existing USB gadget: %w", err) } }; s.changed = true; if s.disconnectDelay != nil { s.disconnectDelay() }
	if _, err := s.fs.stat(functionLink); err == nil { if err := s.fs.remove(functionLink); err != nil && !errors.Is(err, os.ErrNotExist) { return fmt.Errorf("remove stale UAC1 link: %w", err) } } else if !errors.Is(err, os.ErrNotExist) { return fmt.Errorf("inspect stale UAC1 link: %w", err) }
	if _, err := s.fs.stat(functionPath); err == nil { if err := s.fs.remove(functionPath); err != nil { return fmt.Errorf("remove stale UAC1 function: %w", err) } } else if !errors.Is(err, os.ErrNotExist) { return fmt.Errorf("inspect stale UAC1 function: %w", err) }
	if err := s.fs.mkdir(functionPath, 0755); err != nil { return fmt.Errorf("create UAC1 function: %w", err) }; s.functionCreated = true
	for _, attr := range []struct{name, value string}{{"c_chmask", "3"}, {"c_srate", sampleRate}, {"c_ssize", "2"}, {"p_chmask", "3"}, {"p_srate", sampleRate}, {"p_ssize", "2"}} { if err := writeConfigFS(s.fs, filepath.Join(functionPath, attr.name), attr.value); err != nil { return fmt.Errorf("configure UAC1 %s: %w", attr.name, err) } }
	if err := s.fs.symlink(functionPath, functionLink); err != nil { return fmt.Errorf("link UAC1 function: %w", err) }; s.linkCreated = true
	if err := rebindUDC(s.fs, controller); err != nil { return fmt.Errorf("rebind USB gadget: %w", err) }; s.gadgetBound = true
	return nil
}
func writeConfigFS(fs configFS, path, value string) error { return fs.write(path, []byte(value+"\n")) }
func rebindUDC(fs configFS, udc string) error { var err error; for i := 0; i < 30; i++ { err = writeConfigFS(fs, udcPath, udc); if err == nil { return nil }; if !errors.Is(err, syscall.EBUSY) && !strings.Contains(strings.ToLower(err.Error()), "resource busy") { return err }; time.Sleep(100 * time.Millisecond) }; return err }

func (s *audioService) Close() error {
	s.mu.Lock(); if s.closed { s.mu.Unlock(); return nil }; s.closed = true; bridges := append([]*audioBridge(nil), s.bridges...); changed, linkCreated, functionCreated, originalUDC, lockCreated := s.changed, s.linkCreated, s.functionCreated, s.originalUDC, s.lockCreated; resume, lock := s.resumeDaemon, s.audioLock; speakerChanged, speakerCard, speakerOriginal := s.speakerChanged, s.speakerCard, s.speakerOriginal; volumeChanged, volumeOriginal, volumePercent, volumePath := s.speakerVolumeChanged, s.speakerVolumeOriginal, s.speakerPercent, s.volumeSettingsPath; cancel, done := s.controlCancel, s.controlDone; s.controlCancel = nil; s.mu.Unlock()
	if cancel != nil { cancel() }; if done != nil { <-done }
	var errs []error; for _, b := range bridges { if err := b.Close(); err != nil { errs = append(errs, fmt.Errorf("close %s bridge: %w", b.name, err)) } }
	if volumePath != "" { if err := saveVolume(volumePath, volumePercent); err != nil { errs = append(errs, fmt.Errorf("save speaker volume: %w", err)) } }
	if volumeChanged && s.mixer != nil && speakerCard != "" { if err := s.mixer.setSpeakerVolume(speakerCard, volumeOriginal); err != nil { errs = append(errs, fmt.Errorf("restore speaker volume: %w", err)) } }
	if speakerChanged && s.mixer != nil && speakerCard != "" { if err := s.mixer.setSpeakerEnabled(speakerCard, speakerOriginal); err != nil { errs = append(errs, fmt.Errorf("restore physical speaker: %w", err)) } }
	if changed { if s.gadgetBound { if err := writeConfigFS(s.fs, udcPath, ""); err != nil && !errors.Is(err, syscall.ENODEV) { errs = append(errs, fmt.Errorf("unbind USB gadget: %w", err)) } else { s.gadgetBound = false } }; if linkCreated { if err := s.fs.remove(functionLink); err != nil && !errors.Is(err, os.ErrNotExist) { errs = append(errs, fmt.Errorf("remove UAC1 link: %w", err)) } }; if functionCreated { if err := s.fs.remove(functionPath); err != nil && !errors.Is(err, os.ErrNotExist) { errs = append(errs, fmt.Errorf("remove UAC1 function: %w", err)) } }; if originalUDC != "" { if err := rebindUDC(s.fs, originalUDC); err != nil { errs = append(errs, fmt.Errorf("restore USB gadget UDC %q: %w", originalUDC, err)) } } }
	if resume != nil { if err := resume(); err != nil { errs = append(errs, fmt.Errorf("resume USB daemon: %w", err)) } }; if lockCreated && lock != nil { if err := lock.Close(); err != nil { errs = append(errs, fmt.Errorf("release USB Audio lock: %w", err)) } }; return errors.Join(errs...)
}

func waitForCards(ctx context.Context, timeout time.Duration) (string, string, error) { deadline := time.Now().Add(timeout); var stable time.Time; var lp, lg string; for { select { case <-ctx.Done(): return "", "", ctx.Err(); default: }; cards, err := readCards(); p, g := chooseCards(cards); if err == nil && p != "" && g != "" { if p != lp || g != lg || stable.IsZero() { stable = time.Now() }; if time.Since(stable) >= time.Second { return p, g, nil } } else { stable = time.Time{} }; lp, lg = p, g; if time.Now().After(deadline) { return "", "", errors.New("ALSA cards did not expose both the physical codec and UAC1 gadget") }; select { case <-ctx.Done(): return "", "", ctx.Err(); case <-time.After(100 * time.Millisecond): } } }
func readCards() ([]audioCard, error) { data, err := os.ReadFile(cardsPath); if err != nil { return nil, err }; var cards []audioCard; for _, line := range strings.Split(string(data), "\n") { m := cardLine.FindStringSubmatch(line); if len(m) == 3 { i, e := strconv.Atoi(m[1]); if e == nil { cards = append(cards, audioCard{index: i, name: m[2]}) } } }; return cards, nil }
func chooseCards(cards []audioCard) (string, string) { var physical, gadget string; for _, card := range cards { name := strings.ToLower(strings.TrimSpace(card.name)); if strings.Contains(name, "uac") || strings.Contains(name, "gadget") || strings.Contains(name, "c1 usb audio") { if gadget == "" { gadget = cardDeviceName(card.name) }; continue }; if strings.Contains(name, "halley") || strings.Contains(name, "es8326") || card.index == physicalCardFallback { if physical == "" { physical = cardDeviceName(card.name) } } }; return physical, gadget }
func cardDeviceName(name string) string { return fmt.Sprintf("hw:%s,0", strings.TrimSpace(name)) }

// The bridge keeps the physical ALSA process alive and reconnects only the USB
// endpoint. This prevents an idle UAC endpoint from closing ES8326 capture.
type commandRunner func(context.Context, string, ...string) *exec.Cmd
type commandWait struct { done chan struct{}; mu sync.Mutex; err error; flush func() }
func waitCommand(cmd *exec.Cmd, flush func()) *commandWait { w := &commandWait{done: make(chan struct{}), flush: flush}; go func() { err := cmd.Wait(); w.mu.Lock(); w.err = err; w.mu.Unlock(); if flush != nil { flush() }; close(w.done) }(); return w }
func (w *commandWait) wait() error { <-w.done; w.mu.Lock(); defer w.mu.Unlock(); return w.err }
type bridgeLogWriter struct { mu sync.Mutex; name, process, pending string }
func (w *bridgeLogWriter) Write(data []byte) (int, error) { w.mu.Lock(); defer w.mu.Unlock(); w.pending += string(data); for { i := strings.IndexByte(w.pending, '\n'); if i < 0 { break }; log.Printf("bridge=%s process=%s: %s", w.name, w.process, strings.TrimSuffix(w.pending[:i], "\r")); w.pending = w.pending[i+1:] }; return len(data), nil }
func (w *bridgeLogWriter) flush() { w.mu.Lock(); defer w.mu.Unlock(); if w.pending != "" { log.Printf("bridge=%s process=%s: %s", w.name, w.process, w.pending); w.pending = "" } }
type bridgeProcess struct { cmd *exec.Cmd; in io.WriteCloser; out io.ReadCloser; wait *commandWait }
type bridgePair struct { ctx context.Context; source, destination *exec.Cmd; sourceDone, destDone *commandWait; cancel context.CancelFunc; startedAt time.Time; stopOnce sync.Once; relayDone chan struct{}; relayErr error; process *bridgeProcess; usbIn io.WriteCloser; usbOut io.ReadCloser }
type audioBridge struct { ctx context.Context; cancel context.CancelFunc; name, source, destination string; done, startDone chan struct{}; run commandRunner; mu sync.Mutex; current *bridgePair; physical *bridgeProcess; started, closed bool; startOnce, finishOnce sync.Once; startErr, healthErr error; errors []error; maxErrors int; enabled bool; gain float64; wake chan struct{}; queue chan []byte; physicalLost chan struct{} }

func newAudioBridge(parent context.Context, name, source, destination string) *audioBridge { ctx, cancel := context.WithCancel(parent); return &audioBridge{ctx: ctx, cancel: cancel, name: name, source: source, destination: destination, done: make(chan struct{}), startDone: make(chan struct{}), maxErrors: 16, enabled: true, gain: 1, wake: make(chan struct{}, 1), queue: make(chan []byte, bridgeQueueBlocks), physicalLost: make(chan struct{}, 1), run: func(ctx context.Context, name string, args ...string) *exec.Cmd { return exec.CommandContext(ctx, name, args...) }} }
func bridgeArgs(device string) []string { return []string{"-q", "-D", device, "-f", sampleFormat, "-r", sampleRate, "-c", channels, "-t", "raw", "-F", alsaPeriodTime, "-B", alsaBufferTime} }
func (b *audioBridge) command(ctx context.Context, name string, args ...string) (*bridgeProcess, error) { cmd := b.run(ctx, name, args...); writer := &bridgeLogWriter{name: b.name, process: filepath.Base(name)}; cmd.Stderr = writer; p := &bridgeProcess{cmd: cmd}; var err error; if name == "/usr/bin/arecord" { p.out, err = cmd.StdoutPipe() } else { p.in, err = cmd.StdinPipe() }; if err != nil { return nil, err }; if err = cmd.Start(); err != nil { if p.in != nil { _ = p.in.Close() }; if p.out != nil { _ = p.out.Close() }; return nil, err }; p.wait = waitCommand(cmd, writer.flush); return p, nil }
func stopProcess(p *bridgeProcess) { if p == nil { return }; if p.in != nil { _ = p.in.Close() }; if p.out != nil { _ = p.out.Close() }; if p.cmd.Process != nil { _ = p.cmd.Process.Kill() }; if p.wait != nil { _ = p.wait.wait() } }
func enqueue(q chan []byte, data []byte) { if len(data) == 0 { return }; copyData := append([]byte(nil), data...); select { case q <- copyData: return; default: }; select { case <-q: default: }; select { case q <- copyData: default: } }
func drainQueue(q chan []byte) { for { select { case <-q: default: return } } }
func silenceBlock() []byte { return make([]byte, bridgeBlockBytes) }
func scalePCM(data []byte, gain float64) { if gain >= .999 { return }; if gain <= 0 { for i := range data { data[i] = 0 }; return }; for i := 0; i+1 < len(data); i += 2 { sample := int16(uint16(data[i]) | uint16(data[i+1])<<8); value := int(math.Round(float64(sample) * gain)); if value > 32767 { value = 32767 }; if value < -32768 { value = -32768 }; data[i], data[i+1] = byte(value), byte(value>>8) } }
func (b *audioBridge) SetGain(gain float64) { if gain < 0 { gain = 0 }; if gain > 1 { gain = 1 }; b.mu.Lock(); b.gain = gain; b.mu.Unlock() }
func (b *audioBridge) startPhysical() (*bridgeProcess, error) { name, device := "/usr/bin/aplay", b.destination; if b.name == "microphone capture" { name, device = "/usr/bin/arecord", b.source }; return b.command(b.ctx, name, bridgeArgs(device)...) }
func (b *audioBridge) startUSB() (*bridgePair, error) { ctx, cancel := context.WithCancel(b.ctx); name, device := "/usr/bin/arecord", b.source; if b.name == "microphone capture" { name, device = "/usr/bin/aplay", b.destination }; p, err := b.command(ctx, name, bridgeArgs(device)...); if err != nil { cancel(); return nil, err }; pair := &bridgePair{ctx: ctx, cancel: cancel, startedAt: time.Now(), relayDone: make(chan struct{}) }; if b.name == "microphone capture" { pair.destination, pair.destDone = p.cmd, p.wait; pair.usbIn = p.in } else { pair.source, pair.sourceDone = p.cmd, p.wait; pair.usbOut = p.out }; pair.process = p; return pair, nil }

func (b *audioBridge) Start() error { b.startOnce.Do(func() { defer close(b.startDone); b.mu.Lock(); b.started = true; closed, enabled := b.closed, b.enabled; b.mu.Unlock(); if closed || b.ctx.Err() != nil { b.setStartError(context.Canceled); b.finish(); return }; if !enabled { go b.monitor(); return }; go b.monitor() }); b.mu.Lock(); defer b.mu.Unlock(); return b.startErr }
func (b *audioBridge) setStartError(err error) { b.mu.Lock(); b.startErr = err; b.mu.Unlock() }
func (b *audioBridge) finish() { b.finishOnce.Do(func() { close(b.done) }) }

func (b *audioBridge) monitor() { defer b.finish(); for { b.mu.Lock(); enabled, closed, physical := b.enabled, b.closed, b.physical; b.mu.Unlock(); if closed { b.stopPhysical(); return }; if !enabled { select { case <-b.wake: continue; case <-b.ctx.Done(): b.stopPhysical(); return } }; if physical == nil { p, err := b.startPhysical(); if err != nil { b.recordError(fmt.Errorf("%s physical PCM start: %w", b.name, err)); select { case <-time.After(200 * time.Millisecond): case <-b.ctx.Done(): return }; continue }; b.mu.Lock(); b.physical = p; b.healthErr = nil; b.mu.Unlock(); if b.name == "microphone capture" { go b.readPhysical(p) } else { go b.writePhysical(p) } }; pair, err := b.startUSB(); if err != nil { if b.ctx.Err() != nil { b.stopPhysical(); return }; b.logUSBError(err); select { case <-time.After(200 * time.Millisecond): case <-b.wake: case <-b.ctx.Done(): return }; continue }; b.mu.Lock(); b.current = pair; b.healthErr = nil; b.mu.Unlock(); go b.relay(pair); select { case <-pair.done(): b.stopPair(pair); case <-b.wake: b.stopPair(pair); case <-b.physicalLost: b.stopPair(pair); b.stopPhysical(); case <-b.ctx.Done(): b.stopPair(pair); b.stopPhysical(); return }; b.mu.Lock(); if b.current == pair { b.current = nil }; enabled, closed = b.enabled, b.closed; b.mu.Unlock(); if closed { b.stopPhysical(); return }; if !enabled { continue }; select { case <-time.After(100 * time.Millisecond): case <-b.wake: case <-b.ctx.Done(): return } } }
func (p *bridgePair) done() <-chan struct{} { ch := make(chan struct{}); go func() { select { case <-p.relayDone: close(ch); case <-p.sourceDoneOrNever(): close(ch); case <-p.destDoneOrNever(): close(ch) } }(); return ch }
func (p *bridgePair) sourceDoneOrNever() <-chan struct{} { if p.sourceDone != nil { return p.sourceDone.done }; return make(chan struct{}) }
func (p *bridgePair) destDoneOrNever() <-chan struct{} { if p.destDone != nil { return p.destDone.done }; return make(chan struct{}) }
func (b *audioBridge) relay(pair *bridgePair) { defer close(pair.relayDone); if b.name == "microphone capture" { b.writeUSB(pair) } else { b.readUSB(pair) } }
func (b *audioBridge) readUSB(pair *bridgePair) { if pair.usbOut == nil { return }; buf := make([]byte, bridgeBlockBytes); for { n, err := pair.usbOut.Read(buf); if n > 0 { enqueue(b.queue, buf[:n]) }; if err != nil { return } } }
func (b *audioBridge) writeUSB(pair *bridgePair) { if pair.usbIn == nil { return }; for { select { case <-b.ctx.Done(): return; case <-pair.ctx.Done(): return; case data := <-b.queue: b.mu.Lock(); gain := b.gain; b.mu.Unlock(); scalePCM(data, gain); if _, err := pair.usbIn.Write(data); err != nil { return }; case <-time.After(20 * time.Millisecond): } } }
func (b *audioBridge) physicalProcessLost(direction string, err error) {
	if b.ctx.Err() != nil {
		return
	}
	b.recordError(fmt.Errorf("%s physical PCM stopped: %w", direction, err))
	select {
	case b.physicalLost <- struct{}{}:
	default:
	}
}
func (b *audioBridge) readPhysical(p *bridgeProcess) { if p.out == nil { return }; buf := make([]byte, bridgeBlockBytes); for { n, err := p.out.Read(buf); if n > 0 { enqueue(b.queue, buf[:n]) }; if err != nil { b.physicalProcessLost("capture", err); return } } }
func (b *audioBridge) writePhysical(p *bridgeProcess) { if p.in == nil { return }; for { var data []byte; select { case <-b.ctx.Done(): return; case data = <-b.queue: default: data = silenceBlock() }; if _, err := p.in.Write(data); err != nil { b.physicalProcessLost("playback", err); return } } }
func (b *audioBridge) stopPair(pair *bridgePair) { if pair == nil { return }; pair.stopOnce.Do(func() { pair.cancel(); if pair.process != nil { stopProcess(pair.process) }; <-pair.relayDone; drainQueue(b.queue) }) }
func (b *audioBridge) stopPhysical() { b.mu.Lock(); p := b.physical; b.physical = nil; b.mu.Unlock(); stopProcess(p) }
func (b *audioBridge) logUSBError(err error) {
	b.recordError(fmt.Errorf("%s USB endpoint recovering: %w", b.name, err))
}
func (b *audioBridge) Enable() error { b.mu.Lock(); if b.closed { b.mu.Unlock(); return errors.New("bridge is closed") }; b.enabled = true; started := b.started; b.mu.Unlock(); if !started { return b.Start() }; select { case b.wake <- struct{}{}: default: }; return nil }
func (b *audioBridge) Disable() error { b.mu.Lock(); if b.closed { b.mu.Unlock(); return errors.New("bridge is closed") }; b.enabled = false; pair := b.current; b.mu.Unlock(); b.stopPair(pair); select { case b.wake <- struct{}{}: default: }; return nil }
func (b *audioBridge) currentPair() *bridgePair { b.mu.Lock(); defer b.mu.Unlock(); return b.current }
func (b *audioBridge) recordError(err error) { if err == nil { return }; log.Printf("bridge=%s health error: %v", b.name, err); b.mu.Lock(); b.healthErr = err; if len(b.errors) < b.maxErrors { b.errors = append(b.errors, err) }; b.mu.Unlock() }
func (b *audioBridge) healthError() error { b.mu.Lock(); defer b.mu.Unlock(); return b.healthErr }
func (b *audioBridge) Close() error { b.mu.Lock(); if b.closed { started := b.started; b.mu.Unlock(); if started { <-b.startDone; <-b.done }; return nil }; b.closed = true; started := b.started; b.mu.Unlock(); b.cancel(); select { case b.wake <- struct{}{}: default: }; if !started { return nil }; <-b.startDone; <-b.done; b.mu.Lock(); b.current = nil; b.mu.Unlock(); return nil }

