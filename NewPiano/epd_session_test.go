package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv("NEWPIANO_MOCK_EPD_MODE"); mode != "" {
		os.Exit(runMockEPDHelper(mode, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// runMockEPDHelper emulates `/usr/data/c1/bin/C1ancher epd probe|session` when
// tests invoke the test binary itself via C1_EPD_BIN / openEPDSession.
func runMockEPDHelper(mode string, args []string) int {
	if len(args) >= 2 && args[0] == "epd" && args[1] == "probe" {
		switch mode {
		case "probe_ok", "session_ok", "session_fail_second":
			fmt.Println("C1EPD-PROBE 1 supported=1 profile=mock-v1 reason=ok")
			return 0
		case "probe_unsupported_zero":
			fmt.Println("C1EPD-PROBE 1 supported=0 profile=none reason=unsupported")
			return 0
		default:
			fmt.Fprintln(os.Stderr, "unsupported")
			return 1
		}
	}
	if len(args) >= 2 && args[0] == "epd" && args[1] == "session" {
		if mode == "session_ping_fail" {
			var hdr [16]byte
			if _, err := io.ReadFull(os.Stdin, hdr[:]); err != nil {
				return 2
			}
			writeMockReply(os.Stdout, -5)
			return 0
		}
		fastBWCount := 0
		for {
			var hdr [16]byte
			if _, err := io.ReadFull(os.Stdin, hdr[:]); err != nil {
				return 0
			}
			if string(hdr[0:4]) != epdReqMagic {
				writeMockReply(os.Stdout, -22)
				return 1
			}
			op := binary.LittleEndian.Uint16(hdr[4:6])
			payloadLen := binary.LittleEndian.Uint32(hdr[12:16])
			if payloadLen > 45008 {
				writeMockReply(os.Stdout, -22)
				return 1
			}
			if payloadLen > 0 {
				buf := make([]byte, payloadLen)
				if _, err := io.ReadFull(os.Stdin, buf); err != nil {
					return 1
				}
			}
			switch op {
			case epdOpPing:
				writeMockReply(os.Stdout, 0)
			case epdOpFastBW:
				fastBWCount++
				if payloadLen != uint32(len(frame{})) {
					writeMockReply(os.Stdout, -22)
					continue
				}
				if mode == "session_fail_second" && fastBWCount >= 2 {
					writeMockReply(os.Stdout, -5)
					continue
				}
				writeMockReply(os.Stdout, 0)
			case epdOpHandoff:
				writeMockReply(os.Stdout, 0)
				return 0
			default:
				writeMockReply(os.Stdout, -89)
			}
		}
	}
	return 2
}

func writeMockReply(w io.Writer, status int32) {
	var rep [8]byte
	copy(rep[0:4], epdRepMagic)
	binary.LittleEndian.PutUint32(rep[4:8], uint32(status))
	_, _ = w.Write(rep[:])
}

type recordedEPDReq struct {
	op      uint16
	flags   uint16
	arg0    uint32
	payload []byte
}

type mockCloser struct {
	mu     sync.Mutex
	closed int
}

func (c *mockCloser) Close() error {
	c.mu.Lock()
	c.closed++
	c.mu.Unlock()
	return nil
}

func TestEPDBinaryPathOverride(t *testing.T) {
	t.Setenv("C1_EPD_BIN", "")
	if got := epdBinaryPath(); got != defaultEPDBinary {
		t.Fatalf("default epdBinaryPath = %q, want %q", got, defaultEPDBinary)
	}
	t.Setenv("C1_EPD_BIN", "  /custom/path/C1ancher  ")
	if got := epdBinaryPath(); got != "/custom/path/C1ancher" {
		t.Fatalf("custom epdBinaryPath = %q", got)
	}
}

func TestEPDSessionWireProtocolPingFastBWHandoff(t *testing.T) {
	srvInR, cliInW := io.Pipe()
	cliOutR, srvOutW := io.Pipe()

	var (
		mu       sync.Mutex
		requests []recordedEPDReq
		srvDone  = make(chan struct{})
	)
	go func() {
		defer close(srvDone)
		defer srvInR.Close()
		defer srvOutW.Close()
		for {
			var hdr [16]byte
			if _, err := io.ReadFull(srvInR, hdr[:]); err != nil {
				return
			}
			if string(hdr[0:4]) != epdReqMagic {
				writeMockReply(srvOutW, -22)
				return
			}
			op := binary.LittleEndian.Uint16(hdr[4:6])
			flags := binary.LittleEndian.Uint16(hdr[6:8])
			arg0 := binary.LittleEndian.Uint32(hdr[8:12])
			n := binary.LittleEndian.Uint32(hdr[12:16])
			var payload []byte
			if n > 0 {
				payload = make([]byte, n)
				if _, err := io.ReadFull(srvInR, payload); err != nil {
					return
				}
			}
			mu.Lock()
			requests = append(requests, recordedEPDReq{op: op, flags: flags, arg0: arg0, payload: payload})
			mu.Unlock()
			writeMockReply(srvOutW, 0)
			if op == epdOpHandoff {
				return
			}
		}
	}()

	waited := false
	lease := &mockCloser{}
	sess, err := newEPDSessionFromPipes(cliInW, cliOutR, func() error {
		<-srvDone
		waited = true
		return nil
	}, nil, lease)
	if err != nil {
		t.Fatalf("newEPDSessionFromPipes failed: %v", err)
	}

	var f1, f2 frame
	f1[0] = 0xAA
	f1[len(f1)-1] = 0x55
	f2[42] = 0xFF

	if err := sess.drawFastBW(f1, true); err != nil {
		t.Fatalf("drawFastBW initial failed: %v", err)
	}
	if err := sess.drawFastBW(f2, false); err != nil {
		t.Fatalf("drawFastBW differential failed: %v", err)
	}
	if err := sess.close(); err != nil {
		t.Fatalf("close failed: %v", err)
	}
	// Closing twice must be idempotent.
	if err := sess.close(); err != nil {
		t.Fatalf("second close failed: %v", err)
	}

	if !waited {
		t.Fatal("wait callback was not invoked on close")
	}
	if lease.closed != 1 {
		t.Fatalf("dup lease closed %d times, want 1", lease.closed)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 4 {
		t.Fatalf("got %d requests, want 4 (PING, FAST_BW full, FAST_BW diff, HANDOFF)", len(requests))
	}
	if requests[0].op != epdOpPing || requests[0].flags != 0 || len(requests[0].payload) != 0 {
		t.Fatalf("req[0] = %+v, want PING", requests[0])
	}
	if requests[1].op != epdOpFastBW || requests[1].flags != 1 || len(requests[1].payload) != len(f1) || requests[1].payload[0] != 0xAA || requests[1].payload[len(f1)-1] != 0x55 {
		t.Fatalf("req[1] mismatch: op=%d flags=%d len=%d", requests[1].op, requests[1].flags, len(requests[1].payload))
	}
	if requests[2].op != epdOpFastBW || requests[2].flags != 0 || len(requests[2].payload) != len(f2) || requests[2].payload[42] != 0xFF {
		t.Fatalf("req[2] mismatch: op=%d flags=%d len=%d", requests[2].op, requests[2].flags, len(requests[2].payload))
	}
	if requests[3].op != epdOpHandoff || requests[3].flags != 0 || len(requests[3].payload) != 0 {
		t.Fatalf("req[3] = %+v, want HANDOFF", requests[3])
	}
}

func TestEPDSessionSubprocessProbeAndLifecycle(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	// 1) Probe fails when unsupported (exit non-zero or supported=0).
	t.Setenv("NEWPIANO_MOCK_EPD_MODE", "probe_fail")
	if epdProbe(exe) {
		t.Fatal("epdProbe should be false when probe exits non-zero")
	}
	t.Setenv("NEWPIANO_MOCK_EPD_MODE", "probe_unsupported_zero")
	if epdProbe(exe) {
		t.Fatal("epdProbe should be false when supported=0")
	}

	// 2) Probe succeeds and openEPDSession runs PING -> FAST_BW -> HANDOFF.
	t.Setenv("NEWPIANO_MOCK_EPD_MODE", "session_ok")
	if !epdProbe(exe) {
		t.Fatal("epdProbe should be true for supported=1")
	}
	sess, err := openEPDSession(exe, -1)
	if err != nil {
		t.Fatalf("openEPDSession failed: %v", err)
	}
	var f frame
	f[10] = 0x80
	if err := sess.drawFastBW(f, true); err != nil {
		t.Fatalf("subprocess drawFastBW initial: %v", err)
	}
	f[11] = 0x01
	if err := sess.drawFastBW(f, false); err != nil {
		t.Fatalf("subprocess drawFastBW diff: %v", err)
	}
	if err := sess.close(); err != nil {
		t.Fatalf("subprocess close/HANDOFF: %v", err)
	}

	// 3) Session ping failure returns error cleanly.
	t.Setenv("NEWPIANO_MOCK_EPD_MODE", "session_ping_fail")
	if s, err := openEPDSession(exe, -1); err == nil {
		_ = s.close()
		t.Fatal("expected error when PING fails")
	}
}

type fakeFastBWSession struct {
	mu       sync.Mutex
	calls    []bool // forceInitialWhite per call
	failAt   int    // 1-based call index to fail; 0 never fails
	closed   int
	last     frame
}

func (f *fakeFastBWSession) drawFastBW(fr frame, forceInitialWhite bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, forceInitialWhite)
	if f.failAt > 0 && len(f.calls) >= f.failAt {
		return errors.New("epd session broken pipe")
	}
	f.last = fr
	return nil
}

func (f *fakeFastBWSession) close() error {
	f.mu.Lock()
	f.closed++
	f.mu.Unlock()
	return nil
}

func TestDisplayControllerFastBWAndMidSessionFallback(t *testing.T) {
	sess := &fakeFastBWSession{failAt: 3}
	var kernelCalls []bool
	var kernelFrames []frame
	fallbackNotified := 0
	dc := newDisplayController(sess, func(fr frame, full bool) error {
		kernelCalls = append(kernelCalls, full)
		kernelFrames = append(kernelFrames, fr)
		return nil
	}, func() {
		fallbackNotified++
	})

	if !dc.usingSession() || !dc.sessionEverUsed() {
		t.Fatal("expected controller to start with active session")
	}

	var f1, f2, f3, f4 frame
	f1[0] = 1
	f2[0] = 2
	f3[0] = 3
	f4[0] = 4

	// Frame 1 (initial): FAST_BW with force_initial_white=1.
	if err := dc.draw(f1, true); err != nil {
		t.Fatal(err)
	}
	// Duplicate frame 1 without full flag is suppressed.
	if err := dc.draw(f1, false); err != nil {
		t.Fatal(err)
	}
	// Frame 2 (step/key update): FAST_BW with flags=0 (differential).
	if err := dc.draw(f2, false); err != nil {
		t.Fatal(err)
	}
	if len(sess.calls) != 2 || !sess.calls[0] || sess.calls[1] {
		t.Fatalf("unexpected FAST_BW flags before fallback: %v", sess.calls)
	}
	if len(kernelCalls) != 0 {
		t.Fatalf("kernel fallback should not run while session is healthy: %v", kernelCalls)
	}

	// Frame 3 triggers session error -> closes session, notifies fallback, draws
	// Frame 3 via kernel with full=true to resync 0x24/0x26 planes!
	if err := dc.draw(f3, false); err != nil {
		t.Fatalf("mid-session fallback failed: %v", err)
	}
	if dc.usingSession() {
		t.Fatal("controller should have degraded off broken session")
	}
	if !dc.sessionEverUsed() {
		t.Fatal("sessionEverUsed should stay true after degradation")
	}
	if sess.closed != 1 {
		t.Fatalf("broken session closed %d times, want 1", sess.closed)
	}
	if fallbackNotified != 1 {
		t.Fatalf("onFallback called %d times, want 1", fallbackNotified)
	}
	if len(kernelCalls) != 1 || !kernelCalls[0] || kernelFrames[0] != f3 {
		t.Fatalf("first fallback frame must be full refresh of f3: calls=%v", kernelCalls)
	}

	// Frame 4 runs on kernel fast path (full=false).
	if err := dc.draw(f4, false); err != nil {
		t.Fatal(err)
	}
	if len(kernelCalls) != 2 || kernelCalls[1] || kernelFrames[1] != f4 {
		t.Fatalf("subsequent fallback frame should be fast kernel refresh: calls=%v", kernelCalls)
	}

	dc.close()
	if sess.closed != 1 {
		t.Fatalf("close after degradation should not double-close session: %d", sess.closed)
	}
}

func TestDisplayControllerFallbackWithoutSessionAndAsyncWriter(t *testing.T) {
	// Simulates older core (< 2.10.0) where epdProbe returns false.
	var (
		mu    sync.Mutex
		calls []bool
	)
	dc := newDisplayController(nil, func(fr frame, full bool) error {
		mu.Lock()
		calls = append(calls, full)
		mu.Unlock()
		return nil
	}, nil)
	if dc.usingSession() || dc.sessionEverUsed() {
		t.Fatal("expected pure kernel fallback mode")
	}

	var f1, f2 frame
	f1[5] = 0x10
	f2[5] = 0x20
	if err := dc.draw(f1, true); err != nil {
		t.Fatal(err)
	}
	w := newScreenWriter(dc.draw)
	w.submit(f2)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(calls)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	w.close()
	dc.close()

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 || !calls[0] || calls[1] {
		t.Fatalf("unexpected fallback calls: %v, want [true false]", calls)
	}
}
