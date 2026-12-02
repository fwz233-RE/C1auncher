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
	case "sink":
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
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

type countingWriteCloser struct {
	writes int
	bytes  int
}

func (c *countingWriteCloser) Write(p []byte) (int, error) {
	c.writes++
	c.bytes += len(p)
	return len(p), nil
}

func (c *countingWriteCloser) Close() error { return nil }

func TestAudioBridgeWritePhysicalPacesSilence(t *testing.T) {
	bridge := newAudioBridge(context.Background(), "computer playback", "source", "destination")
	bridge.blockInterval = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	sink := &countingWriteCloser{}
	p := &bridgeProcess{
		ctx:    ctx,
		cancel: cancel,
		in:     sink,
		ioDone: make(chan struct{}),
	}
	go bridge.writePhysical(p)
	time.Sleep(110 * time.Millisecond)
	cancel()
	<-p.ioDone

	if sink.writes < 2 || sink.writes > 10 {
		t.Fatalf("silence writes in 110ms = %d, want paced 2..10 blocks (not tight loop)", sink.writes)
	}
	if sink.bytes != sink.writes*bridgeBlockBytes {
		t.Fatalf("silence bytes = %d, want %d", sink.bytes, sink.writes*bridgeBlockBytes)
	}
}

func TestAudioBridgeStopPhysicalDoesNotTriggerLost(t *testing.T) {
	bridge := newAudioBridge(context.Background(), "computer playback", "source", "destination")
	ctx, cancel := context.WithCancel(bridge.ctx)
	r, w := io.Pipe()
	p := &bridgeProcess{
		ctx:    ctx,
		cancel: cancel,
		in:     w,
		ioDone: make(chan struct{}),
	}
	bridge.physical = p
	go bridge.writePhysical(p)
	go func() {
		_, _ = io.Copy(io.Discard, r)
	}()

	time.Sleep(30 * time.Millisecond)
	bridge.stopPhysical()
	_ = r.Close()

	select {
	case <-bridge.physicalLost:
		t.Fatal("intentional stopPhysical triggered physicalLost")
	default:
	}
	if err := bridge.healthError(); err != nil {
		t.Fatalf("intentional stopPhysical recorded healthError: %v", err)
	}
}

type chunkedReader struct {
	chunks [][]byte
	index  int
}

func (r *chunkedReader) Read(p []byte) (int, error) {
	if r.index >= len(r.chunks) {
		return 0, io.EOF
	}
	n := copy(p, r.chunks[r.index])
	if n == len(r.chunks[r.index]) {
		r.index++
	} else {
		r.chunks[r.index] = r.chunks[r.index][n:]
	}
	return n, nil
}

func TestReadAlignedFramesPreservesFourByteBoundary(t *testing.T) {
	src := &chunkedReader{
		chunks: [][]byte{
			{1, 2, 3},
			{4, 5},
			{6, 7, 8, 9, 10, 11},
			{12},
		},
	}
	var got [][]byte
	var flat []byte
	err := readAlignedFrames(src, 8, func(chunk []byte) {
		if len(chunk)%pcmFrameBytes != 0 {
			t.Fatalf("emitted unaligned chunk len=%d", len(chunk))
		}
		got = append(got, append([]byte(nil), chunk...))
		flat = append(flat, chunk...)
	})
	if err != io.EOF {
		t.Fatalf("err = %v, want EOF", err)
	}
	want := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	if string(flat) != string(want) {
		t.Fatalf("reconstructed bytes = %v, want %v (chunks=%v)", flat, want, got)
	}
}

func TestFadeInPCMStartsAtZeroAndReachesFull(t *testing.T) {
	// 4 frames of constant full positive amplitude (0x7fff on L and R).
	data := make([]byte, 4*pcmFrameBytes)
	for i := 0; i < len(data); i += 2 {
		data[i], data[i+1] = 0xff, 0x7f
	}
	fadeInPCM(data, 4)
	firstL := int16(uint16(data[0]) | uint16(data[1])<<8)
	lastL := int16(uint16(data[12]) | uint16(data[13])<<8)
	if firstL != 0 {
		t.Fatalf("first faded sample = %d, want 0", firstL)
	}
	if lastL <= 16000 {
		t.Fatalf("last faded sample = %d, want ramped near full", lastL)
	}
}

func TestAudioBridgeWritePhysicalDoesNotInjectSilenceDuringJitter(t *testing.T) {
	bridge := newAudioBridge(context.Background(), "computer playback", "source", "destination")
	bridge.blockInterval = 15 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	var written [][]byte
	sink := &recordingWriteCloser{onWrite: func(p []byte) {
		written = append(written, append([]byte(nil), p...))
	}}
	p := &bridgeProcess{
		ctx:    ctx,
		cancel: cancel,
		in:     sink,
		ioDone: make(chan struct{}),
	}
	// Pre-seed first active frame so writer leaves idle immediately.
	active := make([]byte, bridgeBlockBytes)
	for i := 0; i < len(active); i += 2 {
		active[i], active[i+1] = 0x10, 0x20
	}
	bridge.enqueueBlock(active)
	go bridge.writePhysical(p)

	// Send 3 more blocks spaced by 25ms (> blockInterval 15ms, < idleGrace 60ms).
	for i := 0; i < 3; i++ {
		time.Sleep(25 * time.Millisecond)
		bridge.enqueueBlock(active)
	}
	time.Sleep(15 * time.Millisecond)
	cancel()
	<-p.ioDone

	if len(written) != 4 {
		t.Fatalf("writes during jittered active stream = %d, want exactly 4 (no spurious silence)", len(written))
	}
}

type recordingWriteCloser struct {
	onWrite func([]byte)
}

func (r *recordingWriteCloser) Write(p []byte) (int, error) {
	if r.onWrite != nil {
		r.onWrite(p)
	}
	return len(p), nil
}

func (r *recordingWriteCloser) Close() error { return nil }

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
