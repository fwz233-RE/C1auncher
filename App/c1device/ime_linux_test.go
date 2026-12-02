//go:build linux

package c1device

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestLinuxIMESeqpacketSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "c1device-ime-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(dir, "socket")

	listener, err := unix.Socket(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(listener)
	if err := unix.Bind(listener, &unix.SockaddrUnix{Name: sockPath}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := unix.Listen(listener, 1); err != nil {
		t.Fatal(err)
	}

	if !imeSocketPresent(sockPath) {
		t.Fatalf("expected valid socket to be detected")
	}

	done := make(chan error, 1)
	go func() {
		connFD, _, err := unix.Accept(listener)
		if err != nil {
			done <- err
			return
		}
		defer unix.Close(connFD)
		buf := make([]byte, IMEMaxPacket)
		for i := 0; i < 3; i++ {
			n, _, _, _, err := unix.Recvmsg(connFD, buf, nil, 0)
			if err != nil || n == 0 {
				done <- err
				return
			}
			var reply []byte
			switch i {
			case 0: // STATUS
				reply = buildMockReply(buf[:n], IMEFlagReady, IMEStatusOK, "", "", nil)
			case 1: // MODE Chinese
				reply = buildMockReply(buf[:n], IMEFlagReady|IMEFlagChinese|IMEFlagConsumed, IMEStatusOK, "", "", nil)
			case 2: // KEY 'n'
				reply = buildMockReply(buf[:n], IMEFlagReady|IMEFlagChinese|IMEFlagComposing|IMEFlagConsumed,
					IMEStatusOK, "n", "", []string{"你", "呢"})
			}
			if err := unix.Sendmsg(connFD, reply, nil, nil, unix.MSG_NOSIGNAL); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()

	client, err := OpenIMEAt(sockPath, 2*time.Second)
	if err != nil {
		t.Fatalf("OpenIMEAt: %v", err)
	}
	defer client.Close()

	if resp, err := client.SetChinese(true); err != nil || !resp.Chinese() {
		t.Fatalf("SetChinese: %+v %v", resp, err)
	}
	if resp, err := client.SendKey('n', 0); err != nil || resp.Preedit != "n" || len(resp.Candidates) != 2 {
		t.Fatalf("SendKey: %+v %v", resp, err)
	}
	if err := <-done; err != nil {
		t.Fatalf("mock server error: %v", err)
	}

	// Reject world-readable socket permissions.
	if err := os.Chmod(sockPath, 0o644); err != nil {
		t.Fatal(err)
	}
	if imeSocketPresent(sockPath) {
		t.Fatalf("expected 0644 socket to be rejected")
	}
	if _, err := OpenIMEAt(sockPath, time.Second); err == nil {
		t.Fatalf("expected OpenIMEAt to reject 0644 socket")
	}
}
