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
	"sync/atomic"
	"syscall"
	"time"
)

const (
	gadgetRoot                = "/sys/kernel/config/usb_gadget/demo"
	udcPath                   = gadgetRoot + "/UDC"
	configPath                = gadgetRoot + "/configs/c.1"
	functionPath              = gadgetRoot + "/functions/uac1.c1audio"
	functionLink              = configPath + "/uac1.c1audio"
	lockPath                  = "/tmp/c1usb-audio.lock"
	cardsPath                 = "/proc/asound/cards"
	volumeSettingsDefaultPath = "/storage/c1/usb-audio/volume.json"
	defaultSpeakerVolume      = 81
	physicalCardFallback      = 0
	sampleRate                = "48000"
	channels                  = "2"
	sampleFormat              = "S16_LE"
	pcmFrameBytes             = 4
	alsaPeriodTime            = "10000"
	alsaBufferTime            = "40000"
	volumeControl             = "DAC"
	volumeStep                = 5
	bridgeBlockBytes          = 1920
	bridgeBlockDuration       = 10 * time.Millisecond
	bridgeIdleGraceBlocks     = 4
	bridgeQueueBlocks         = 3
	bridgeFadeFrames          = 64
	hostControlPollInterval   = 350 * time.Millisecond
	usbFailureAlertThreshold  = 3
)

var (
	cardLine           = regexp.MustCompile(`^\s*(\d+)\s+\[([^]]+)\]`)
	speakerValue       = regexp.MustCompile(`(?m)Playback \[(on|off)\]`)
	volumeLimits       = regexp.MustCompile(`(?m)Limits: Playback (\d+) - (\d+)`)
	volumeCurrent      = regexp.MustCompile(`(?m)Mono: Playback (\d+) \[`)
	controlValue       = regexp.MustCompile(`(?m): values=(-?\d+)`)
	controlLimits      = regexp.MustCompile(`min=(-?\d+),max=(-?\d+)`)
	controlSwitch      = regexp.MustCompile(`(?m): values=(on|off|[01])`)
	controlListLine    = regexp.MustCompile(`numid=(\d+),.*name='([^']+)'`)
	sharedSilenceBlock = make([]byte, bridgeBlockBytes)
)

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

type gadgetControlSnapshot struct {
	captureVolumeOK  bool
	captureVolume    int
	captureMin       int
	captureMax       int
	captureMutedOK   bool
	captureMuted     bool
	playbackVolumeOK bool
	playbackVolume   int
	playbackMin      int
	playbackMax      int
	playbackMutedOK  bool
	playbackMuted    bool
}

type gadgetSnapshotReader interface {
	readSnapshot(card string) (gadgetControlSnapshot, error)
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

type amixerRunner func(args ...string) ([]byte, error)

type systemGadgetMixer struct {
	mu         sync.Mutex
	cachedCard string
	numids     map[string]string
	run        amixerRunner
}

func newSystemGadgetMixer() *systemGadgetMixer {
	return &systemGadgetMixer{
		run: func(args ...string) ([]byte, error) {
			return exec.Command("/usr/bin/amixer", args...).CombinedOutput()
		},
	}
}

func (m *systemGadgetMixer) execAmixer(args ...string) ([]byte, error) {
	if m.run != nil {
		return m.run(args...)
	}
	return exec.Command("/usr/bin/amixer", args...).CombinedOutput()
}

func parseGadgetControlList(output string) map[string]string {
	result := make(map[string]string)
	for _, line := range strings.Split(output, "\n") {
		match := controlListLine.FindStringSubmatch(line)
		if len(match) == 3 {
			result[match[2]] = match[1]
		}
	}
	return result
}

func parseGadgetContents(output string) (gadgetControlSnapshot, map[string]string) {
	var snap gadgetControlSnapshot
	numids := make(map[string]string)
	var currentName string
	var curMin, curMax int
	var hasLimits bool

	for _, line := range strings.Split(output, "\n") {
		if match := controlListLine.FindStringSubmatch(line); len(match) == 3 {
			currentName = match[2]
			numids[currentName] = match[1]
			curMin, curMax, hasLimits = 0, 1, false
			continue
		}
		if currentName == "" {
			continue
		}
		if limits := controlLimits.FindStringSubmatch(line); len(limits) == 3 {
			curMin, _ = strconv.Atoi(limits[1])
			curMax, _ = strconv.Atoi(limits[2])
			hasLimits = true
		}
		switch currentName {
		case "PCM Capture Volume":
			if val, _, _, err := parseGadgetControl(line); err == nil && hasLimits {
				snap.captureVolume = val
				snap.captureMin = curMin
				snap.captureMax = curMax
				snap.captureVolumeOK = true
			}
		case "PCM Capture Switch":
			if enabled, err := parseGadgetSwitch(line); err == nil {
				snap.captureMuted = !enabled
				snap.captureMutedOK = true
			}
		case "PCM Playback Volume":
			if val, _, _, err := parseGadgetControl(line); err == nil && hasLimits {
				snap.playbackVolume = val
				snap.playbackMin = curMin
				snap.playbackMax = curMax
				snap.playbackVolumeOK = true
			}
		case "PCM Playback Switch":
			if enabled, err := parseGadgetSwitch(line); err == nil {
				snap.playbackMuted = !enabled
				snap.playbackMutedOK = true
			}
		}
	}
	return snap, numids
}

func (m *systemGadgetMixer) readSnapshot(card string) (gadgetControlSnapshot, error) {
	index, err := cardIndex(card)
	if err != nil {
		return gadgetControlSnapshot{}, err
	}
	output, err := m.execAmixer("-c", index, "contents")
	if err != nil {
		return gadgetControlSnapshot{}, fmt.Errorf("read UAC controls contents: %w: %s", err, strings.TrimSpace(string(output)))
	}
	snap, numids := parseGadgetContents(string(output))
	if len(numids) > 0 {
		m.mu.Lock()
		m.cachedCard = card
		m.numids = numids
		m.mu.Unlock()
	}
	if !snap.captureVolumeOK && !snap.captureMutedOK && !snap.playbackVolumeOK && !snap.playbackMutedOK {
		return snap, errors.New("UAC contents returned no recognized audio controls")
	}
	return snap, nil
}

func (m *systemGadgetMixer) resolveSelector(card, controlName, fallbackNumid string) (string, error) {
	index, err := cardIndex(card)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	if m.cachedCard == card && m.numids != nil {
		if id, ok := m.numids[controlName]; ok {
			m.mu.Unlock()
			return "numid=" + id, nil
		}
		m.mu.Unlock()
		return "numid=" + fallbackNumid, nil
	}
	m.mu.Unlock()

	output, err := m.execAmixer("-c", index, "controls")
	if err == nil {
		parsed := parseGadgetControlList(string(output))
		if len(parsed) > 0 {
			m.mu.Lock()
			m.cachedCard = card
			m.numids = parsed
			id, ok := parsed[controlName]
			m.mu.Unlock()
			if ok {
				return "numid=" + id, nil
			}
		}
	}
	return "numid=" + fallbackNumid, nil
}

func (m *systemGadgetMixer) invalidateCache(card string) {
	m.mu.Lock()
	if m.cachedCard == card {
		m.cachedCard = ""
		m.numids = nil
	}
	m.mu.Unlock()
}

func (m *systemGadgetMixer) getControl(card, controlName, fallbackNumid string) (string, error) {
	index, err := cardIndex(card)
	if err != nil {
		return "", err
	}
	selector, err := m.resolveSelector(card, controlName, fallbackNumid)
	if err != nil {
		return "", err
	}
	output, err := m.execAmixer("-c", index, "cget", selector)
	if err != nil {
		m.invalidateCache(card)
		// Fallback once by exact name in case controls list changed or omitted it.
		output, nameErr := m.execAmixer("-c", index, "cget", "name="+controlName)
		if nameErr == nil {
			return string(output), nil
		}
		return "", fmt.Errorf("read UAC control %s (%s): %w: %s", controlName, selector, err, strings.TrimSpace(string(output)))
	}
	return string(output), nil
}

func (m *systemGadgetMixer) setControl(card, controlName, fallbackNumid string, value int) error {
	index, err := cardIndex(card)
	if err != nil {
		return err
	}
	selector, err := m.resolveSelector(card, controlName, fallbackNumid)
	if err != nil {
		return err
	}
	output, err := m.execAmixer("-c", index, "-q", "cset", selector, strconv.Itoa(value))
	if err != nil {
		m.invalidateCache(card)
		if _, nameErr := m.execAmixer("-c", index, "-q", "cset", "name="+controlName, strconv.Itoa(value)); nameErr == nil {
			return nil
		}
		return fmt.Errorf("set UAC control %s (%s): %w: %s", controlName, selector, err, strings.TrimSpace(string(output)))
	}
	return nil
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

func parseGadgetSwitch(output string) (bool, error) {
	match := controlSwitch.FindStringSubmatch(output)
	if len(match) != 2 {
		return false, errors.New("UAC switch has no value")
	}
	return match[1] == "on" || match[1] == "1", nil
}

func (m *systemGadgetMixer) playbackVolume(card string) (int, int, int, error) {
	output, err := m.getControl(card, "PCM Playback Volume", "2")
	if err != nil {
		return 0, 0, 0, err
	}
	return parseGadgetControl(output)
}

func (m *systemGadgetMixer) setPlaybackVolume(card string, value int) error {
	return m.setControl(card, "PCM Playback Volume", "2", value)
}

func (m *systemGadgetMixer) playbackMuted(card string) (bool, error) {
	output, err := m.getControl(card, "PCM Playback Switch", "1")
	if err != nil {
		return false, err
	}
	enabled, err := parseGadgetSwitch(output)
	return !enabled, err
}

func (m *systemGadgetMixer) captureVolume(card string) (int, int, int, error) {
	output, err := m.getControl(card, "PCM Capture Volume", "4")
	if err != nil {
		return 0, 0, 0, err
	}
	return parseGadgetControl(output)
}

func (m *systemGadgetMixer) setCaptureVolume(card string, value int) error {
	return m.setControl(card, "PCM Capture Volume", "4", value)
}

func (m *systemGadgetMixer) captureMuted(card string) (bool, error) {
	output, err := m.getControl(card, "PCM Capture Switch", "3")
	if err != nil {
		return false, err
	}
	enabled, err := parseGadgetSwitch(output)
	return !enabled, err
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
	mu                                                                                    sync.Mutex
	physicalCard, gadgetCard, originalUDC, controller                                     string
	changed, gadgetBound, linkCreated, functionCreated, lockCreated                       bool
	pauseDaemon                                                                           func() (func() error, error)
	resumeDaemon                                                                          func() error
	disconnectDelay                                                                       func()
	audioLock                                                                             audioLock
	acquireLock                                                                           audioLockAcquirer
	speakerCard                                                                           string
	speakerOriginal, speakerChanged                                                       bool
	speakerAppliedEnabled, speakerAppliedKnown                                            bool
	speakerVolumeCurrent, speakerVolumeMinimum, speakerVolumeMaximum, speakerVolumeOriginal int
	speakerPercent                                                                        int
	volumeEpoch                                                                           uint64
	volumeInitialized                                                                     bool
	speakerVolumeChanged                                                                  bool
	volumeSettingsPath                                                                    string
	speakerUserEnabled                                                                    bool
	hostPlaybackKnown, hostPlaybackMuted                                                  bool
	hostPlaybackRaw, hostPlaybackMin, hostPlaybackMax                                     int
	microphoneMuted                                                                       bool
	closed                                                                                bool
	bridges                                                                               []*audioBridge
	fs                                                                                    configFS
	mixer                                                                                 speakerMixer
	gadgetMixer                                                                           gadgetPlaybackMixer
	controlCancel                                                                         context.CancelFunc
	controlDone                                                                           chan struct{}
	runtimeLockPath                                                                       string
}

func newAudioService() *audioService {
	return &audioService{
		fs:                 osConfigFS{},
		mixer:              systemSpeakerMixer{},
		gadgetMixer:        newSystemGadgetMixer(),
		runtimeLockPath:    lockPath,
		volumeSettingsPath: volumeSettingsDefaultPath,
		acquireLock:        acquireAudioLock,
		pauseDaemon:        pauseUDCDaemons,
		disconnectDelay:    func() { time.Sleep(time.Second) },
	}
}

func (s *audioService) Start(ctx context.Context) error {
	if err := s.prepareGadget(); err != nil {
		return s.fail(err)
	}
	physical, gadget, err := waitForCards(ctx, 6*time.Second)
	if err != nil {
		return s.fail(err)
	}

	s.mu.Lock()
	mixer := s.mixer
	volumePath := s.volumeSettingsPath
	s.mu.Unlock()

	volume, min, max, err := mixer.speakerVolume(physical)
	if err != nil {
		return s.fail(fmt.Errorf("inspect physical speaker volume: %w", err))
	}
	volumePercent, saved := loadSavedVolume(volumePath)
	if !saved {
		volumePercent = defaultSpeakerVolume
	}
	volumePercent = clampVolume(volumePercent, 0, 100)
	targetRaw := volumeToRaw(volumePercent, min, max)

	s.mu.Lock()
	s.physicalCard, s.gadgetCard = physical, gadget
	s.speakerCard = physical
	s.speakerVolumeMinimum, s.speakerVolumeMaximum, s.speakerVolumeOriginal = min, max, volume
	s.speakerPercent = volumePercent
	s.speakerVolumeCurrent = volume
	s.volumeInitialized = true
	s.mu.Unlock()

	if targetRaw != volume {
		if err := mixer.setSpeakerVolume(physical, targetRaw); err != nil {
			return s.fail(fmt.Errorf("apply saved speaker volume: %w", err))
		}
		s.mu.Lock()
		s.speakerVolumeCurrent = targetRaw
		s.speakerVolumeChanged = true
		s.mu.Unlock()
	}

	speakerOn, err := mixer.speakerEnabled(physical)
	if err != nil {
		return s.fail(fmt.Errorf("inspect physical speaker: %w", err))
	}
	s.mu.Lock()
	s.speakerOriginal = speakerOn
	s.speakerUserEnabled = true
	s.speakerAppliedEnabled = speakerOn
	s.speakerAppliedKnown = true
	s.mu.Unlock()

	if !speakerOn {
		if err := mixer.setSpeakerEnabled(physical, true); err != nil {
			return s.fail(fmt.Errorf("enable physical speaker: %w", err))
		}
		s.mu.Lock()
		s.speakerChanged = true
		s.speakerAppliedEnabled = true
		s.mu.Unlock()
	}

	// Both controls start logically enabled. The microphone bridge never closes the
	// physical capture PCM when Windows leaves its recording endpoint idle.
	bridges := []*audioBridge{
		newAudioBridge(ctx, "computer playback", gadget, physical),
		newAudioBridge(ctx, "microphone capture", physical, gadget),
	}
	s.mu.Lock()
	s.bridges = bridges
	s.mu.Unlock()

	for _, bridge := range bridges {
		if err := bridge.Start(); err != nil {
			return s.fail(fmt.Errorf("start %s bridge: %w", bridge.name, err))
		}
	}

	controlCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cancel()
		return context.Canceled
	}
	s.controlCancel, s.controlDone = cancel, done
	s.mu.Unlock()
	go s.monitorHostControls(controlCtx, done)
	return nil
}

func (s *audioService) cardNames() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.physicalCard, s.gadgetCard
}

func (s *audioService) SetSpeakerEnabled(enabled bool) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("audio service is closed")
	}
	bridge, card, mixer := s.bridgeLocked(0), s.speakerCard, s.mixer
	original := s.speakerOriginal
	s.mu.Unlock()
	if bridge == nil || card == "" || mixer == nil {
		return errors.New("audio service is not started")
	}
	if err := mixer.setSpeakerEnabled(card, enabled); err != nil {
		return fmt.Errorf("set physical speaker: %w", err)
	}
	s.mu.Lock()
	s.speakerUserEnabled = enabled
	s.speakerChanged = enabled != original
	s.speakerAppliedEnabled = enabled
	s.speakerAppliedKnown = true
	s.mu.Unlock()
	if enabled {
		return bridge.Enable()
	}
	return bridge.Disable()
}

func clampVolume(value, minimum, maximum int) int {
	if value < minimum {
		return minimum
	}
	if value > maximum {
		return maximum
	}
	return value
}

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
	if path == "" {
		return 0, false
	}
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
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.speakerCard == "" || s.speakerVolumeMaximum <= s.speakerVolumeMinimum {
		return 0, 0, 0, errors.New("audio service is not started")
	}
	return s.speakerVolumeCurrent, s.speakerVolumeMinimum, s.speakerVolumeMaximum, nil
}

func (s *audioService) adjustSpeakerVolume(deltaPercent int) error {
	s.mu.Lock()
	if s.closed || s.speakerCard == "" || s.mixer == nil || s.speakerVolumeMaximum <= s.speakerVolumeMinimum {
		s.mu.Unlock()
		return errors.New("audio service is not started")
	}
	card, mixer := s.speakerCard, s.mixer
	min, max, currentPercent := s.speakerVolumeMinimum, s.speakerVolumeMaximum, s.speakerPercent
	currentRaw, hostMuted := s.speakerVolumeCurrent, s.hostPlaybackMuted
	hostKnown, hostMin, hostMax := s.hostPlaybackKnown, s.hostPlaybackMin, s.hostPlaybackMax
	gadget, gadgetCard := s.gadgetMixer, s.gadgetCard
	s.mu.Unlock()

	nextPercent := clampVolume(currentPercent+deltaPercent, 0, 100)
	if nextPercent == currentPercent {
		return nil
	}

	nextRaw := volumeToRaw(nextPercent, min, max)
	appliedRaw := currentRaw
	if !hostMuted && nextRaw != currentRaw {
		if err := mixer.setSpeakerVolume(card, nextRaw); err != nil {
			return fmt.Errorf("set speaker volume: %w", err)
		}
		appliedRaw = nextRaw
	}

	var syncedHost bool
	var nextHostRaw int
	if hostKnown && gadget != nil && gadgetCard != "" && hostMax > hostMin {
		nextHostRaw = volumeToRaw(nextPercent, hostMin, hostMax)
		if err := gadget.setCaptureVolume(gadgetCard, nextHostRaw); err == nil {
			syncedHost = true
		}
	}

	s.mu.Lock()
	s.speakerPercent = nextPercent
	s.volumeEpoch++
	s.speakerVolumeCurrent = appliedRaw
	if appliedRaw != s.speakerVolumeOriginal {
		s.speakerVolumeChanged = true
	}
	if syncedHost {
		s.hostPlaybackRaw = nextHostRaw
	}
	s.mu.Unlock()
	return nil
}

func (s *audioService) SetMicrophoneEnabled(enabled bool) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("audio service is closed")
	}
	bridge := s.bridgeLocked(1)
	s.mu.Unlock()
	if bridge == nil {
		return errors.New("audio service is not started")
	}
	if enabled {
		return bridge.Enable()
	}
	return bridge.Disable()
}

func (s *audioService) bridgeLocked(index int) *audioBridge {
	if index < 0 || index >= len(s.bridges) {
		return nil
	}
	return s.bridges[index]
}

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

func (s *audioService) healthError() error {
	s.mu.Lock()
	bridges := append([]*audioBridge(nil), s.bridges...)
	s.mu.Unlock()
	for _, b := range bridges {
		if err := b.healthError(); err != nil {
			return err
		}
	}
	return nil
}

func (s *audioService) enabledStates() (bool, bool) {
	s.mu.Lock()
	bridges := append([]*audioBridge(nil), s.bridges...)
	s.mu.Unlock()
	var speakerOn, micOn bool
	if len(bridges) > 0 && bridges[0] != nil {
		speakerOn = bridges[0].isEnabled()
	}
	if len(bridges) > 1 && bridges[1] != nil {
		micOn = bridges[1].isEnabled()
	}
	return speakerOn, micOn
}

func (s *audioService) mutedStates() (bool, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hostPlaybackMuted, s.microphoneMuted
}

func (s *audioService) fail(err error) error {
	if closeErr := s.Close(); closeErr != nil {
		return errors.Join(err, closeErr)
	}
	return err
}

func (s *audioService) monitorHostControls(ctx context.Context, done chan struct{}) {
	defer func() {
		s.mu.Lock()
		if s.controlDone == done {
			s.controlDone = nil
		}
		s.mu.Unlock()
		close(done)
	}()
	// Sync once immediately so baseline UAC controls align with the saved volume.
	s.syncHostControls()
	ticker := time.NewTicker(hostControlPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.syncHostControls()
		}
	}
}

func (s *audioService) syncHostControls() {
	s.mu.Lock()
	if s.closed || s.gadgetMixer == nil || s.gadgetCard == "" {
		s.mu.Unlock()
		return
	}
	mixer, card := s.gadgetMixer, s.gadgetCard
	speakerUser := s.speakerUserEnabled
	appliedEnabled, appliedKnown := s.speakerAppliedEnabled, s.speakerAppliedKnown
	currentDAC, min, max, physicalCard := s.speakerVolumeCurrent, s.speakerVolumeMinimum, s.speakerVolumeMaximum, s.speakerCard
	speakerPercent := s.speakerPercent
	volumeEpoch := s.volumeEpoch
	hostKnown, prevHostRaw := s.hostPlaybackKnown, s.hostPlaybackRaw
	speakerMixer := s.mixer
	mic := s.bridgeLocked(1)
	s.mu.Unlock()

	// Read all UAC controls in a single amixer invocation when supported to avoid
	// periodic multi-fork jitter on the single-core MIPS CPU.
	var snap gadgetControlSnapshot
	var snapshotOK bool
	if reader, ok := mixer.(gadgetSnapshotReader); ok {
		if s, err := reader.readSnapshot(card); err == nil {
			snap = s
			snapshotOK = true
		}
	}

	// 1. Sync host playback (PC -> Device Speaker) volume and mute independently.
	var hostRaw, pmin, pmax int
	var muted bool
	var volumeErr, muteErr error
	if snapshotOK && snap.captureVolumeOK && snap.captureMutedOK {
		hostRaw, pmin, pmax, muted = snap.captureVolume, snap.captureMin, snap.captureMax, snap.captureMuted
	} else {
		hostRaw, pmin, pmax, volumeErr = mixer.captureVolume(card)
		muted, muteErr = mixer.captureMuted(card)
	}
	if volumeErr == nil && muteErr == nil && pmax > pmin && max > min {
		hostRaw = clampVolume(hostRaw, pmin, pmax)
		nextPercent := speakerPercent
		effectiveHostRaw := hostRaw

		if !hostKnown {
			// On first observation, align the UAC control to our loaded/default volume
			// instead of letting the kernel's initial UAC value overwrite saved settings.
			desiredHostRaw := volumeToRaw(speakerPercent, pmin, pmax)
			if desiredHostRaw != hostRaw {
				if err := mixer.setCaptureVolume(card, desiredHostRaw); err == nil {
					effectiveHostRaw = desiredHostRaw
				}
			}
		} else if hostRaw != prevHostRaw {
			nextPercent = rawToVolumePercent(hostRaw, pmin, pmax)
		}

		s.mu.Lock()
		stale := s.closed || s.volumeEpoch != volumeEpoch
		s.mu.Unlock()
		if !stale {
			effectiveDAC := volumeToRaw(nextPercent, min, max)
			if muted {
				effectiveDAC = min
			}
			if effectiveDAC != currentDAC && speakerMixer != nil && physicalCard != "" {
				if err := speakerMixer.setSpeakerVolume(physicalCard, effectiveDAC); err == nil {
					currentDAC = effectiveDAC
				}
			}
			if speakerMixer != nil && physicalCard != "" && (!appliedKnown || appliedEnabled != speakerUser) {
				if err := speakerMixer.setSpeakerEnabled(physicalCard, speakerUser); err != nil {
					log.Printf("host playback speaker switch sync failed: %v", err)
				} else {
					appliedEnabled = speakerUser
					appliedKnown = true
				}
			}

			s.mu.Lock()
			if !s.closed && s.volumeEpoch == volumeEpoch {
				s.speakerVolumeCurrent = currentDAC
				s.speakerPercent = nextPercent
				s.hostPlaybackKnown = true
				s.hostPlaybackMin = pmin
				s.hostPlaybackMax = pmax
				s.hostPlaybackRaw = effectiveHostRaw
				s.hostPlaybackMuted = muted
				s.speakerAppliedEnabled = appliedEnabled
				s.speakerAppliedKnown = appliedKnown
				if currentDAC != s.speakerVolumeOriginal || muted {
					s.speakerVolumeChanged = true
				}
			}
			s.mu.Unlock()
		}
	}

	// 2. Sync host microphone (Device Mic -> PC) volume and mute independently.
	var micVolume, micMin, micMax int
	var micMuted bool
	var micVolumeErr, micMuteErr error
	if snapshotOK && snap.playbackVolumeOK && snap.playbackMutedOK {
		micVolume, micMin, micMax, micMuted = snap.playbackVolume, snap.playbackMin, snap.playbackMax, snap.playbackMuted
	} else {
		micVolume, micMin, micMax, micVolumeErr = mixer.playbackVolume(card)
		micMuted, micMuteErr = mixer.playbackMuted(card)
	}
	if mic != nil && micVolumeErr == nil && micMuteErr == nil && micMax > micMin {
		micVolume = clampVolume(micVolume, micMin, micMax)
		gain := float64(micVolume-micMin) / float64(micMax-micMin)
		if micMuted {
			gain = 0
		}
		mic.SetGain(gain)
		s.mu.Lock()
		if !s.closed {
			s.microphoneMuted = micMuted
		}
		s.mu.Unlock()
	}
}

func (s *audioService) prepareGadget() error {
	s.mu.Lock()
	if s.fs == nil {
		s.fs = osConfigFS{}
	}
	if s.mixer == nil {
		s.mixer = systemSpeakerMixer{}
	}
	if s.gadgetMixer == nil {
		s.gadgetMixer = newSystemGadgetMixer()
	}
	if s.runtimeLockPath == "" {
		s.runtimeLockPath = lockPath
	}
	if s.acquireLock == nil {
		s.acquireLock = acquireAudioLock
	}
	if s.pauseDaemon == nil {
		s.pauseDaemon = pauseUDCDaemons
	}
	fs := s.fs
	lockPathVal := s.runtimeLockPath
	acquireLockFn := s.acquireLock
	pauseDaemonFn := s.pauseDaemon
	disconnectDelay := s.disconnectDelay
	s.mu.Unlock()

	lock, err := acquireLockFn(lockPathVal)
	if err != nil {
		return fmt.Errorf("another USB Audio instance owns the gadget, or lock is unavailable: %w", err)
	}
	s.mu.Lock()
	s.audioLock, s.lockCreated = lock, true
	s.mu.Unlock()

	resume, err := pauseDaemonFn()
	if err != nil {
		return fmt.Errorf("stop USB daemon: %w", err)
	}
	s.mu.Lock()
	s.resumeDaemon = resume
	s.mu.Unlock()

	if _, err := fs.stat(gadgetRoot); err != nil {
		return fmt.Errorf("existing USB gadget is unavailable: %w", err)
	}
	data, err := fs.read(udcPath)
	if err != nil {
		return fmt.Errorf("read UDC: %w", err)
	}
	originalUDC := strings.TrimSpace(string(data))
	controller := originalUDC
	if controller == "" {
		controller = "13500000.otg"
		if _, err := fs.stat("/sys/class/udc/" + controller); err != nil {
			return fmt.Errorf("USB controller unavailable: %w", err)
		}
	}
	s.mu.Lock()
	s.originalUDC = originalUDC
	s.controller = controller
	s.mu.Unlock()

	if originalUDC != "" {
		if err := writeConfigFS(fs, udcPath, ""); err != nil {
			return fmt.Errorf("unbind existing USB gadget: %w", err)
		}
	}
	s.mu.Lock()
	s.changed = true
	s.mu.Unlock()

	if disconnectDelay != nil {
		disconnectDelay()
	}
	if _, err := fs.stat(functionLink); err == nil {
		if err := fs.remove(functionLink); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove stale UAC1 link: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect stale UAC1 link: %w", err)
	}
	if _, err := fs.stat(functionPath); err == nil {
		if err := fs.remove(functionPath); err != nil {
			return fmt.Errorf("remove stale UAC1 function: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect stale UAC1 function: %w", err)
	}
	if err := fs.mkdir(functionPath, 0755); err != nil {
		return fmt.Errorf("create UAC1 function: %w", err)
	}
	s.mu.Lock()
	s.functionCreated = true
	s.mu.Unlock()

	attrs := []struct{ name, value string }{
		{"c_chmask", "3"},
		{"c_srate", sampleRate},
		{"c_ssize", "2"},
		{"p_chmask", "3"},
		{"p_srate", sampleRate},
		{"p_ssize", "2"},
	}
	for _, attr := range attrs {
		if err := writeConfigFS(fs, filepath.Join(functionPath, attr.name), attr.value); err != nil {
			return fmt.Errorf("configure UAC1 %s: %w", attr.name, err)
		}
	}
	if err := fs.symlink(functionPath, functionLink); err != nil {
		return fmt.Errorf("link UAC1 function: %w", err)
	}
	s.mu.Lock()
	s.linkCreated = true
	s.mu.Unlock()

	if err := rebindUDC(fs, controller); err != nil {
		return fmt.Errorf("rebind USB gadget: %w", err)
	}
	s.mu.Lock()
	s.gadgetBound = true
	s.mu.Unlock()
	return nil
}

func writeConfigFS(fs configFS, path, value string) error {
	return fs.write(path, []byte(value+"\n"))
}

func rebindUDC(fs configFS, udc string) error {
	var err error
	for i := 0; i < 30; i++ {
		err = writeConfigFS(fs, udcPath, udc)
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EBUSY) && !strings.Contains(strings.ToLower(err.Error()), "resource busy") {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
	return err
}

func (s *audioService) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	bridges := append([]*audioBridge(nil), s.bridges...)
	changed := s.changed
	gadgetBound := s.gadgetBound
	linkCreated := s.linkCreated
	functionCreated := s.functionCreated
	originalUDC := s.originalUDC
	lockCreated := s.lockCreated
	resume, lock := s.resumeDaemon, s.audioLock
	speakerChanged, speakerCard, speakerOriginal := s.speakerChanged, s.speakerCard, s.speakerOriginal
	volumeChanged, volumeOriginal := s.speakerVolumeChanged, s.speakerVolumeOriginal
	volumeInitialized, volumePercent, volumePath := s.volumeInitialized, s.speakerPercent, s.volumeSettingsPath
	fs, mixer := s.fs, s.mixer
	cancel, done := s.controlCancel, s.controlDone
	s.controlCancel = nil
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}

	var errs []error
	for _, b := range bridges {
		if err := b.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close %s bridge: %w", b.name, err))
		}
	}
	if volumeInitialized && volumePath != "" {
		if err := saveVolume(volumePath, volumePercent); err != nil {
			errs = append(errs, fmt.Errorf("save speaker volume: %w", err))
		}
	}
	if volumeChanged && mixer != nil && speakerCard != "" {
		if err := mixer.setSpeakerVolume(speakerCard, volumeOriginal); err != nil {
			errs = append(errs, fmt.Errorf("restore speaker volume: %w", err))
		}
	}
	if speakerChanged && mixer != nil && speakerCard != "" {
		if err := mixer.setSpeakerEnabled(speakerCard, speakerOriginal); err != nil {
			errs = append(errs, fmt.Errorf("restore physical speaker: %w", err))
		}
	}
	if changed && fs != nil {
		if gadgetBound {
			if err := writeConfigFS(fs, udcPath, ""); err != nil && !errors.Is(err, syscall.ENODEV) {
				errs = append(errs, fmt.Errorf("unbind USB gadget: %w", err))
			} else {
				s.mu.Lock()
				s.gadgetBound = false
				s.mu.Unlock()
			}
		}
		if linkCreated {
			if err := fs.remove(functionLink); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, fmt.Errorf("remove UAC1 link: %w", err))
			}
		}
		if functionCreated {
			if err := fs.remove(functionPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, fmt.Errorf("remove UAC1 function: %w", err))
			}
		}
		if originalUDC != "" {
			if err := rebindUDC(fs, originalUDC); err != nil {
				errs = append(errs, fmt.Errorf("restore USB gadget UDC %q: %w", originalUDC, err))
			}
		}
	}
	if resume != nil {
		if err := resume(); err != nil {
			errs = append(errs, fmt.Errorf("resume USB daemon: %w", err))
		}
	}
	if lockCreated && lock != nil {
		if err := lock.Close(); err != nil {
			errs = append(errs, fmt.Errorf("release USB Audio lock: %w", err))
		}
	}
	return errors.Join(errs...)
}

func waitForCards(ctx context.Context, timeout time.Duration) (string, string, error) {
	deadline := time.Now().Add(timeout)
	var stable time.Time
	var lp, lg string
	for {
		select {
		case <-ctx.Done():
			return "", "", ctx.Err()
		default:
		}
		cards, err := readCards()
		p, g := chooseCards(cards)
		if err == nil && p != "" && g != "" {
			if p != lp || g != lg || stable.IsZero() {
				stable = time.Now()
			}
			if time.Since(stable) >= time.Second {
				return p, g, nil
			}
		} else {
			stable = time.Time{}
		}
		lp, lg = p, g
		if time.Now().After(deadline) {
			return "", "", errors.New("ALSA cards did not expose both the physical codec and UAC1 gadget")
		}
		select {
		case <-ctx.Done():
			return "", "", ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func readCards() ([]audioCard, error) {
	data, err := os.ReadFile(cardsPath)
	if err != nil {
		return nil, err
	}
	var cards []audioCard
	for _, line := range strings.Split(string(data), "\n") {
		m := cardLine.FindStringSubmatch(line)
		if len(m) == 3 {
			i, e := strconv.Atoi(m[1])
			if e == nil {
				cards = append(cards, audioCard{index: i, name: m[2]})
			}
		}
	}
	return cards, nil
}

func chooseCards(cards []audioCard) (string, string) {
	var physical, gadget string
	for _, card := range cards {
		name := strings.ToLower(strings.TrimSpace(card.name))
		if strings.Contains(name, "uac") || strings.Contains(name, "gadget") || strings.Contains(name, "c1 usb audio") {
			if gadget == "" {
				gadget = cardDeviceName(card.name)
			}
			continue
		}
		if strings.Contains(name, "halley") || strings.Contains(name, "es8326") || card.index == physicalCardFallback {
			if physical == "" {
				physical = cardDeviceName(card.name)
			}
		}
	}
	return physical, gadget
}

func cardDeviceName(name string) string {
	return fmt.Sprintf("hw:%s,0", strings.TrimSpace(name))
}

// The bridge keeps the physical ALSA process alive and reconnects only the USB
// endpoint. This prevents an idle UAC endpoint from closing ES8326 capture.
type commandRunner func(context.Context, string, ...string) *exec.Cmd

type commandWait struct {
	done  chan struct{}
	mu    sync.Mutex
	err   error
	flush func()
}

func waitCommand(cmd *exec.Cmd, flush func()) *commandWait {
	w := &commandWait{done: make(chan struct{}), flush: flush}
	go func() {
		err := cmd.Wait()
		w.mu.Lock()
		w.err = err
		w.mu.Unlock()
		if flush != nil {
			flush()
		}
		close(w.done)
	}()
	return w
}

func (w *commandWait) wait() error {
	<-w.done
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

type bridgeLogWriter struct {
	mu      sync.Mutex
	name    string
	process string
	pending string
}

func (w *bridgeLogWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pending += string(data)
	for {
		i := strings.IndexByte(w.pending, '\n')
		if i < 0 {
			break
		}
		log.Printf("bridge=%s process=%s: %s", w.name, w.process, strings.TrimSuffix(w.pending[:i], "\r"))
		w.pending = w.pending[i+1:]
	}
	return len(data), nil
}

func (w *bridgeLogWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.pending != "" {
		log.Printf("bridge=%s process=%s: %s", w.name, w.process, w.pending)
		w.pending = ""
	}
}

type bridgeProcess struct {
	ctx    context.Context
	cancel context.CancelFunc
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    io.ReadCloser
	wait   *commandWait
	ioDone chan struct{}
}

type bridgePair struct {
	ctx                 context.Context
	source, destination *exec.Cmd
	sourceDone          *commandWait
	destDone            *commandWait
	cancel              context.CancelFunc
	startedAt           time.Time
	stopOnce            sync.Once
	relayDone           chan struct{}
	process             *bridgeProcess
	usbIn               io.WriteCloser
	usbOut              io.ReadCloser
}

func (p *bridgePair) sourceDoneCh() <-chan struct{} {
	if p.sourceDone != nil {
		return p.sourceDone.done
	}
	return nil
}

func (p *bridgePair) destDoneCh() <-chan struct{} {
	if p.destDone != nil {
		return p.destDone.done
	}
	return nil
}

type audioBridge struct {
	ctx                context.Context
	cancel             context.CancelFunc
	name               string
	source             string
	destination        string
	done               chan struct{}
	startDone          chan struct{}
	run                commandRunner
	mu                 sync.Mutex
	current            *bridgePair
	physical           *bridgeProcess
	started            bool
	closed             bool
	startOnce          sync.Once
	finishOnce         sync.Once
	startErr           error
	healthErr          error
	errors             []error
	maxErrors          int
	enabled            bool
	gain               float64
	wake               chan struct{}
	queue              chan []byte
	physicalLost       chan struct{}
	blockInterval      time.Duration
	dropped            atomic.Bool
}

func newAudioBridge(parent context.Context, name, source, destination string) *audioBridge {
	ctx, cancel := context.WithCancel(parent)
	return &audioBridge{
		ctx:           ctx,
		cancel:        cancel,
		name:          name,
		source:        source,
		destination:   destination,
		done:          make(chan struct{}),
		startDone:     make(chan struct{}),
		maxErrors:     16,
		enabled:       true,
		gain:          1,
		wake:          make(chan struct{}, 1),
		queue:         make(chan []byte, bridgeQueueBlocks),
		physicalLost:  make(chan struct{}, 1),
		blockInterval: bridgeBlockDuration,
		run: func(ctx context.Context, name string, args ...string) *exec.Cmd {
			return exec.CommandContext(ctx, name, args...)
		},
	}
}

func bridgeArgs(device string) []string {
	return []string{
		"-q", "-D", device,
		"-f", sampleFormat,
		"-r", sampleRate,
		"-c", channels,
		"-t", "raw",
		"-F", alsaPeriodTime,
		"-B", alsaBufferTime,
	}
}

func (b *audioBridge) command(parent context.Context, name string, args ...string) (*bridgeProcess, error) {
	ctx, cancel := context.WithCancel(parent)
	cmd := b.run(ctx, name, args...)
	writer := &bridgeLogWriter{name: b.name, process: filepath.Base(name)}
	cmd.Stderr = writer
	p := &bridgeProcess{ctx: ctx, cancel: cancel, cmd: cmd}
	var err error
	if name == "/usr/bin/arecord" {
		p.out, err = cmd.StdoutPipe()
	} else {
		p.in, err = cmd.StdinPipe()
	}
	if err != nil {
		cancel()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		cancel()
		if p.in != nil {
			_ = p.in.Close()
		}
		if p.out != nil {
			_ = p.out.Close()
		}
		return nil, err
	}
	p.wait = waitCommand(cmd, writer.flush)
	return p, nil
}

func stopProcess(p *bridgeProcess) {
	if p == nil {
		return
	}
	if p.cancel != nil {
		p.cancel()
	}
	if p.in != nil {
		_ = p.in.Close()
	}
	if p.out != nil {
		_ = p.out.Close()
	}
	if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	if p.wait != nil {
		_ = p.wait.wait()
	}
	if p.ioDone != nil {
		<-p.ioDone
	}
}

func enqueue(q chan []byte, data []byte) bool {
	if len(data) == 0 {
		return false
	}
	copyData := append([]byte(nil), data...)
	select {
	case q <- copyData:
		return false
	default:
	}
	dropped := false
	select {
	case <-q:
		dropped = true
	default:
	}
	select {
	case q <- copyData:
	default:
		dropped = true
	}
	return dropped
}

func (b *audioBridge) enqueueBlock(data []byte) {
	if enqueue(b.queue, data) {
		b.dropped.Store(true)
	}
}

func (b *audioBridge) consumeDropped() bool {
	return b.dropped.Swap(false)
}

func readAlignedFrames(r io.Reader, blockBytes int, emit func([]byte)) error {
	if blockBytes < pcmFrameBytes {
		blockBytes = pcmFrameBytes
	}
	blockBytes -= blockBytes % pcmFrameBytes
	buf := make([]byte, blockBytes+pcmFrameBytes)
	carry := 0
	for {
		n, err := r.Read(buf[carry : carry+blockBytes])
		total := carry + n
		aligned := total - (total % pcmFrameBytes)
		if aligned > 0 {
			emit(buf[:aligned])
		}
		carry = total - aligned
		if carry > 0 && aligned > 0 {
			copy(buf[:carry], buf[aligned:total])
		}
		if err != nil {
			return err
		}
	}
}

func fadeInPCM(data []byte, frames int) {
	totalFrames := len(data) / pcmFrameBytes
	if frames <= 0 || totalFrames == 0 {
		return
	}
	if frames > totalFrames {
		frames = totalFrames
	}
	for frame := 0; frame < frames; frame++ {
		factor := float64(frame) / float64(frames)
		base := frame * pcmFrameBytes
		for ch := 0; ch < 2; ch++ {
			offset := base + ch*2
			sample := int16(uint16(data[offset]) | uint16(data[offset+1])<<8)
			value := int(math.Round(float64(sample) * factor))
			if value > 32767 {
				value = 32767
			}
			if value < -32768 {
				value = -32768
			}
			data[offset], data[offset+1] = byte(value), byte(value>>8)
		}
	}
}

func drainQueue(q chan []byte) {
	for {
		select {
		case <-q:
		default:
			return
		}
	}
}

func drainSignal(ch chan struct{}) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

func scalePCM(data []byte, gain float64) {
	if gain >= .999 {
		return
	}
	if gain <= 0 {
		for i := range data {
			data[i] = 0
		}
		return
	}
	for i := 0; i+1 < len(data); i += 2 {
		sample := int16(uint16(data[i]) | uint16(data[i+1])<<8)
		value := int(math.Round(float64(sample) * gain))
		if value > 32767 {
			value = 32767
		}
		if value < -32768 {
			value = -32768
		}
		data[i], data[i+1] = byte(value), byte(value>>8)
	}
}

func (b *audioBridge) SetGain(gain float64) {
	if gain < 0 {
		gain = 0
	}
	if gain > 1 {
		gain = 1
	}
	b.mu.Lock()
	b.gain = gain
	b.mu.Unlock()
}

func (b *audioBridge) isEnabled() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.enabled
}

func (b *audioBridge) startPhysical() (*bridgeProcess, error) {
	name, device := "/usr/bin/aplay", b.destination
	if b.name == "microphone capture" {
		name, device = "/usr/bin/arecord", b.source
	}
	p, err := b.command(b.ctx, name, bridgeArgs(device)...)
	if err != nil {
		return nil, err
	}
	p.ioDone = make(chan struct{})
	return p, nil
}

func (b *audioBridge) startUSB() (*bridgePair, error) {
	ctx, cancel := context.WithCancel(b.ctx)
	name, device := "/usr/bin/arecord", b.source
	if b.name == "microphone capture" {
		name, device = "/usr/bin/aplay", b.destination
	}
	p, err := b.command(ctx, name, bridgeArgs(device)...)
	if err != nil {
		cancel()
		return nil, err
	}
	pair := &bridgePair{
		ctx:       ctx,
		cancel:    cancel,
		startedAt: time.Now(),
		relayDone: make(chan struct{}),
		process:   p,
	}
	if b.name == "microphone capture" {
		pair.destination, pair.destDone = p.cmd, p.wait
		pair.usbIn = p.in
	} else {
		pair.source, pair.sourceDone = p.cmd, p.wait
		pair.usbOut = p.out
	}
	return pair, nil
}

func (b *audioBridge) Start() error {
	b.startOnce.Do(func() {
		defer close(b.startDone)
		b.mu.Lock()
		b.started = true
		closed := b.closed
		b.mu.Unlock()
		if closed || b.ctx.Err() != nil {
			b.setStartError(context.Canceled)
			b.finish()
			return
		}
		go b.monitor()
	})
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.startErr
}

func (b *audioBridge) setStartError(err error) {
	b.mu.Lock()
	b.startErr = err
	b.mu.Unlock()
}

func (b *audioBridge) finish() {
	b.finishOnce.Do(func() { close(b.done) })
}

func (b *audioBridge) monitor() {
	defer func() {
		b.stopPhysical()
		b.finish()
	}()
	usbFailures := 0
	for {
		b.mu.Lock()
		enabled, closed, physical := b.enabled, b.closed, b.physical
		b.mu.Unlock()
		if closed || b.ctx.Err() != nil {
			return
		}
		if !enabled {
			select {
			case <-b.wake:
				continue
			case <-b.physicalLost:
				b.stopPhysical()
				continue
			case <-b.ctx.Done():
				return
			}
		}
		if physical == nil {
			drainSignal(b.physicalLost)
			p, err := b.startPhysical()
			if err != nil {
				if b.ctx.Err() != nil {
					return
				}
				b.recordError(fmt.Errorf("%s physical PCM start: %w", b.name, err))
				select {
				case <-time.After(200 * time.Millisecond):
				case <-b.ctx.Done():
					return
				}
				continue
			}
			b.mu.Lock()
			b.physical = p
			b.healthErr = nil
			b.mu.Unlock()
			if b.name == "microphone capture" {
				go b.readPhysical(p)
			} else {
				go b.writePhysical(p)
			}
		}

		pair, err := b.startUSB()
		if err != nil {
			if b.ctx.Err() != nil {
				return
			}
			usbFailures++
			log.Printf("bridge=%s USB endpoint start failed (%d): %v", b.name, usbFailures, err)
			if usbFailures >= usbFailureAlertThreshold {
				b.recordError(fmt.Errorf("%s USB endpoint recovering: %w", b.name, err))
			}
			select {
			case <-time.After(200 * time.Millisecond):
			case <-b.wake:
			case <-b.physicalLost:
				b.stopPhysical()
			case <-b.ctx.Done():
				return
			}
			continue
		}

		usbFailures = 0
		b.mu.Lock()
		b.current = pair
		b.healthErr = nil
		b.mu.Unlock()

		go b.relay(pair)
		select {
		case <-pair.relayDone:
			b.stopPair(pair)
		case <-pair.sourceDoneCh():
			b.stopPair(pair)
		case <-pair.destDoneCh():
			b.stopPair(pair)
		case <-b.wake:
			b.stopPair(pair)
		case <-b.physicalLost:
			b.stopPair(pair)
			b.stopPhysical()
		case <-b.ctx.Done():
			b.stopPair(pair)
			return
		}

		b.mu.Lock()
		if b.current == pair {
			b.current = nil
		}
		enabled, closed = b.enabled, b.closed
		b.mu.Unlock()
		if closed || b.ctx.Err() != nil {
			return
		}
		if !enabled {
			continue
		}
		select {
		case <-time.After(100 * time.Millisecond):
		case <-b.wake:
		case <-b.physicalLost:
			b.stopPhysical()
		case <-b.ctx.Done():
			return
		}
	}
}

func (b *audioBridge) relay(pair *bridgePair) {
	defer close(pair.relayDone)
	if b.name == "microphone capture" {
		b.writeUSB(pair)
	} else {
		b.readUSB(pair)
	}
}

func (b *audioBridge) readUSB(pair *bridgePair) {
	if pair.usbOut == nil {
		return
	}
	_ = readAlignedFrames(pair.usbOut, bridgeBlockBytes, b.enqueueBlock)
}

func (b *audioBridge) writeUSB(pair *bridgePair) {
	if pair.usbIn == nil {
		return
	}
	// Discard stale microphone frames buffered while USB capture was idle.
	drainQueue(b.queue)
	b.consumeDropped()
	needFade := true
	for {
		select {
		case <-b.ctx.Done():
			return
		case <-pair.ctx.Done():
			return
		case data := <-b.queue:
			if b.consumeDropped() {
				needFade = true
			}
			if needFade {
				fadeInPCM(data, bridgeFadeFrames)
				needFade = false
			}
			b.mu.Lock()
			gain := b.gain
			b.mu.Unlock()
			scalePCM(data, gain)
			if _, err := pair.usbIn.Write(data); err != nil {
				return
			}
		}
	}
}

func (b *audioBridge) physicalProcessLost(p *bridgeProcess, direction string, err error) {
	if b.ctx.Err() != nil || (p != nil && p.ctx.Err() != nil) {
		return
	}
	b.recordError(fmt.Errorf("%s physical PCM stopped: %w", direction, err))
	select {
	case b.physicalLost <- struct{}{}:
	default:
	}
}

func (b *audioBridge) readPhysical(p *bridgeProcess) {
	defer close(p.ioDone)
	if p.out == nil {
		return
	}
	err := readAlignedFrames(p.out, bridgeBlockBytes, b.enqueueBlock)
	b.physicalProcessLost(p, "capture", err)
}

func (b *audioBridge) writePhysical(p *bridgeProcess) {
	defer close(p.ioDone)
	if p.in == nil {
		return
	}
	interval := b.blockInterval
	if interval <= 0 {
		interval = bridgeBlockDuration
	}
	idleGrace := interval * bridgeIdleGraceBlocks
	idle := true
	timer := time.NewTimer(interval)
	defer timer.Stop()
	resetTimer := func(d time.Duration) {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(d)
	}
	for {
		var data []byte
		select {
		case <-p.ctx.Done():
			return
		case <-b.ctx.Done():
			return
		case data = <-b.queue:
			dropped := b.consumeDropped()
			if idle || dropped {
				fadeInPCM(data, bridgeFadeFrames)
				idle = false
			}
			// While active audio is flowing, wait up to idleGrace (4x period)
			// before injecting silence so normal scheduling jitter never injects pops.
			resetTimer(idleGrace)
		case <-timer.C:
			idle = true
			data = sharedSilenceBlock
			resetTimer(interval)
		}
		if _, err := p.in.Write(data); err != nil {
			b.physicalProcessLost(p, "playback", err)
			return
		}
	}
}

func (b *audioBridge) stopPair(pair *bridgePair) {
	if pair == nil {
		return
	}
	pair.stopOnce.Do(func() {
		pair.cancel()
		if pair.process != nil {
			stopProcess(pair.process)
		}
		<-pair.relayDone
		drainQueue(b.queue)
	})
}

func (b *audioBridge) stopPhysical() {
	b.mu.Lock()
	p := b.physical
	b.physical = nil
	b.mu.Unlock()
	stopProcess(p)
}

func (b *audioBridge) Enable() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return errors.New("bridge is closed")
	}
	b.enabled = true
	started := b.started
	b.mu.Unlock()
	if !started {
		return b.Start()
	}
	select {
	case b.wake <- struct{}{}:
	default:
	}
	return nil
}

func (b *audioBridge) Disable() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return errors.New("bridge is closed")
	}
	b.enabled = false
	pair := b.current
	b.mu.Unlock()
	b.stopPair(pair)
	select {
	case b.wake <- struct{}{}:
	default:
	}
	return nil
}

func (b *audioBridge) currentPair() *bridgePair {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.current
}

func (b *audioBridge) recordError(err error) {
	if err == nil {
		return
	}
	log.Printf("bridge=%s health error: %v", b.name, err)
	b.mu.Lock()
	b.healthErr = err
	if len(b.errors) < b.maxErrors {
		b.errors = append(b.errors, err)
	}
	b.mu.Unlock()
}

func (b *audioBridge) healthError() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.healthErr
}

func (b *audioBridge) Close() error {
	b.mu.Lock()
	if b.closed {
		started := b.started
		b.mu.Unlock()
		if started {
			<-b.startDone
			<-b.done
		}
		return nil
	}
	b.closed = true
	started := b.started
	b.mu.Unlock()
	b.cancel()
	select {
	case b.wake <- struct{}{}:
	default:
	}
	if !started {
		return nil
	}
	<-b.startDone
	<-b.done
	b.mu.Lock()
	b.current = nil
	b.mu.Unlock()
	return nil
}
