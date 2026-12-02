package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBridgeChild(t *testing.T) {
	if os.Getenv("C1_USB_AUDIO_BRIDGE_CHILD") != "1" {
		return
	}
	switch os.Getenv("C1_USB_AUDIO_BRIDGE_MODE") {
	case "write":
		_, _ = os.Stdout.Write([]byte("pcm samples"))
		os.Exit(0)
	case "read":
		data, err := io.ReadAll(os.Stdin)
		if err != nil || string(data) != "pcm samples" {
			os.Exit(3)
		}
		os.Exit(0)
	case "fail":
		os.Exit(2)
	case "reconnect":
		role := os.Getenv("C1_USB_AUDIO_BRIDGE_ROLE")
		marker := os.Getenv("C1_USB_AUDIO_BRIDGE_MARKER")
		if marker != "" {
			file, err := os.OpenFile(marker, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
			if err == nil {
				_, _ = fmt.Fprintf(file, "%s %d\n", role, os.Getpid())
				_ = file.Close()
			}
		}
		if role == "arecord" {
			exitMarker := os.Getenv("C1_USB_AUDIO_BRIDGE_EXIT_MARKER")
			if exitMarker != "" {
				file, err := os.OpenFile(exitMarker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
				if err == nil {
					_ = file.Close()
					os.Exit(0)
				}
			}
		}
	}
	for {
		time.Sleep(time.Hour)
	}
}

func TestAudioBridgeDisabledStartEnableClose(t *testing.T) {
	bridge := testProcessBridge(context.Background())
	bridge.enabled = false
	if err := bridge.Start(); err != nil {
		t.Fatalf("disabled bridge start: %v", err)
	}
	if bridge.currentPair() != nil {
		t.Fatal("disabled bridge started an ALSA pair")
	}
	if err := bridge.Enable(); err != nil {
		t.Fatalf("enable disabled bridge: %v", err)
	}
	waitForBridgePair(t, bridge, true)
	if err := bridge.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAudioBridgeStartDisableEnableClose(t *testing.T) {
	bridge := testProcessBridge(context.Background())
	if err := bridge.Start(); err != nil {
		t.Fatal(err)
	}
	waitForBridgePair(t, bridge, true)

	if err := bridge.Disable(); err != nil {
		t.Fatal(err)
	}
	waitForBridgePair(t, bridge, false)

	if err := bridge.Enable(); err != nil {
		t.Fatal(err)
	}
	waitForBridgePair(t, bridge, true)

	if err := bridge.Close(); err != nil {
		t.Fatal(err)
	}
	if bridge.currentPair() != nil {
		t.Fatal("current bridge pair remains after Close")
	}
	if err := bridge.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestAudioBridgeMicrophoneDisableDoesNotHang(t *testing.T) {
	bridge := newAudioBridge(context.Background(), "microphone capture", "source", "destination")
	bridge.run = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=TestBridgeChild")
		cmd.Env = append(os.Environ(), "C1_USB_AUDIO_BRIDGE_CHILD=1", "C1_USB_AUDIO_BRIDGE_MODE=hold")
		return cmd
	}
	if err := bridge.Start(); err != nil {
		t.Fatal(err)
	}
	waitForBridgePair(t, bridge, true)
	disabled := make(chan error, 1)
	go func() { disabled <- bridge.Disable() }()
	select {
	case err := <-disabled:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("microphone Disable did not finish")
	}
	if err := bridge.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAudioBridgeUSBEndpointExitKeepsPhysicalProcess(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "starts")
	exitMarker := filepath.Join(dir, "exit-once")
	bridge := testReconnectBridge(context.Background(), marker, exitMarker)
	if err := bridge.Start(); err != nil {
		t.Fatal(err)
	}
	waitForBridgePair(t, bridge, true)
	waitForRoleLines(t, marker, "arecord", 2)
	if err := bridge.Close(); err != nil {
		t.Fatal(err)
	}

	lines := readMarkerLines(t, marker)
	var physical []string
	var usb []string
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		switch fields[0] {
		case "aplay":
			physical = append(physical, fields[1])
		case "arecord":
			usb = append(usb, fields[1])
		}
	}
	if len(physical) != 1 {
		t.Fatalf("physical process starts = %v, want exactly one process", physical)
	}
	if len(usb) < 2 {
		t.Fatalf("USB endpoint starts = %v, want a reconnect", usb)
	}
}

func TestAudioBridgeQueueKeepsLatestBlocks(t *testing.T) {
	q := make(chan []byte, bridgeQueueBlocks)
	for i := 0; i < bridgeQueueBlocks+3; i++ {
		enqueue(q, []byte{byte(i)})
	}
	for want := 3; want < bridgeQueueBlocks+3; want++ {
		select {
		case got := <-q:
			if len(got) != 1 || got[0] != byte(want) {
				t.Fatalf("queue item = %v, want %d", got, want)
			}
		default:
			t.Fatalf("queue ended before item %d", want)
		}
	}
	select {
	case got := <-q:
		t.Fatalf("queue contains unexpected extra item %v", got)
	default:
	}

	before := len(q)
	enqueue(q, nil)
	if len(q) != before {
		t.Fatal("enqueue(nil) changed queue")
	}
}

func TestScalePCM(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		gain float64
		want []byte
	}{
		{name: "unity", in: []byte{0x01, 0x00, 0xff, 0x7f}, gain: 1, want: []byte{0x01, 0x00, 0xff, 0x7f}},
		{name: "half", in: []byte{0x02, 0x00, 0xfc, 0xff}, gain: .5, want: []byte{0x01, 0x00, 0xfe, 0xff}},
		{name: "mute", in: []byte{0x01, 0x00, 0xff, 0x7f, 0x7f}, gain: 0, want: []byte{0, 0, 0, 0, 0}},
		{name: "odd length", in: []byte{0x02, 0x00, 0x7f}, gain: .5, want: []byte{0x01, 0x00, 0x7f}},
		{name: "above unity is unchanged", in: []byte{0xff, 0x7f, 0x00, 0x80}, gain: 2, want: []byte{0xff, 0x7f, 0x00, 0x80}},

	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := append([]byte(nil), tc.in...)
			scalePCM(got, tc.gain)
			if string(got) != string(tc.want) {
				t.Fatalf("scalePCM(%v, %v) = %v, want %v", tc.in, tc.gain, got, tc.want)
			}
		})
	}
}

func TestAudioBridgeCloseReapsProcesses(t *testing.T) {
	bridge := testProcessBridge(context.Background())
	if err := bridge.Start(); err != nil {
		t.Fatal(err)
	}
	waitForBridgePair(t, bridge, true)
	if err := bridge.Close(); err != nil {
		t.Fatal(err)
	}
	bridge.mu.Lock()
	physical := bridge.physical
	current := bridge.current
	bridge.mu.Unlock()
	if physical != nil || current != nil {
		t.Fatal("Close left bridge processes or pair referenced")
	}
}

func TestAudioBridgeContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	bridge := testProcessBridge(ctx)
	if err := bridge.Start(); err != nil {
		t.Fatal(err)
	}
	waitForBridgePair(t, bridge, true)

	cancel()
	closeDone := make(chan error, 1)
	go func() { closeDone <- bridge.Close() }()
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not finish after context cancellation")
	}
}

func testReconnectBridge(ctx context.Context, marker, exitMarker string) *audioBridge {
	bridge := newAudioBridge(ctx, "test", "source", "destination")
	bridge.run = func(ctx context.Context, name string, _ ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=TestBridgeChild")
		role := filepath.Base(name)
		cmd.Env = append(os.Environ(),
			"C1_USB_AUDIO_BRIDGE_CHILD=1",
			"C1_USB_AUDIO_BRIDGE_MODE=reconnect",
			"C1_USB_AUDIO_BRIDGE_ROLE="+role,
			"C1_USB_AUDIO_BRIDGE_MARKER="+marker,
			"C1_USB_AUDIO_BRIDGE_EXIT_MARKER="+exitMarker,
		)
		return cmd
	}
	return bridge
}

func readMarkerLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func waitForRoleLines(t *testing.T, path, role string, count int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil {
			seen := 0
			for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
				if fields := strings.Fields(line); len(fields) == 2 && fields[0] == role {
					seen++
				}
			}
			if seen >= count {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("marker %q did not reach %d %s lines", path, count, role)
}

func testProcessBridge(ctx context.Context) *audioBridge {
	bridge := newAudioBridge(ctx, "test", "source", "destination")
	bridge.run = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=TestBridgeChild")
		mode := os.Getenv("C1_USB_AUDIO_BRIDGE_MODE")
		if mode == "" {
			mode = "hold"
		}
		cmd.Env = append(os.Environ(), "C1_USB_AUDIO_BRIDGE_CHILD=1", "C1_USB_AUDIO_BRIDGE_MODE="+mode)
		return cmd
	}
	return bridge
}

func waitForBridgePair(t *testing.T, bridge *audioBridge, want bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if (bridge.currentPair() != nil) == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	if want {
		t.Fatal("bridge did not start")
	}
	t.Fatal("bridge did not stop")
}
