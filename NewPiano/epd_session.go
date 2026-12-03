package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	defaultEPDBinary = "/usr/data/c1/bin/C1ancher"
	epdProbeTimeout  = 3 * time.Second

	epdReqMagic = "C1E1"
	epdRepMagic = "C1R1"

	epdOpStaticGray32 uint16 = 1
	epdOpFastBW       uint16 = 2
	epdOpDynBegin     uint16 = 3
	epdOpDynFrame     uint16 = 4
	epdOpDynEnd       uint16 = 5
	epdOpPing         uint16 = 6
	epdOpHandoff      uint16 = 7
)

func epdBinaryPath() string {
	if custom := strings.TrimSpace(os.Getenv("C1_EPD_BIN")); custom != "" {
		return custom
	}
	return defaultEPDBinary
}

// epdProbe checks whether the target C1ancher core supports hardware direct
// EPD sessions (C1ancher 2.10.0+ on a whitelisted kernel).
func epdProbe(bin string) bool {
	if strings.TrimSpace(bin) == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), epdProbeTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "epd", "probe").Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), "supported=1")
}

type epdStderrBuffer struct {
	mu   sync.Mutex
	text []byte
}

func (b *epdStderrBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	const limit = 2048
	if len(b.text) < limit {
		b.text = append(b.text, p[:min(len(p), limit-len(b.text))]...)
	}
	return len(p), nil
}

func (b *epdStderrBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.text))
}

// epdSession manages a persistent `C1ancher epd session` child process speaking
// the synchronous C1E1/C1R1 binary protocol.
type epdSession struct {
	mu       sync.Mutex
	stdin    io.WriteCloser
	stdout   io.ReadCloser
	wait     func() error
	stderr   *epdStderrBuffer
	dupLease io.Closer
	closed   bool
}

func openEPDSession(bin string, fallbackLeaseFD int) (*epdSession, error) {
	args := []string{"epd", "session"}
	var extraFiles []*os.File
	dupFile := dupLeaseForChild(fallbackLeaseFD)
	if dupFile != nil {
		extraFiles = append(extraFiles, dupFile)
		args = append(args, "--lease-fd", "3")
	}

	cmd := exec.Command(bin, args...)
	cmd.ExtraFiles = extraFiles
	stdin, err := cmd.StdinPipe()
	if err != nil {
		if dupFile != nil {
			_ = dupFile.Close()
		}
		return nil, fmt.Errorf("epd stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		if dupFile != nil {
			_ = dupFile.Close()
		}
		return nil, fmt.Errorf("epd stdout pipe: %w", err)
	}
	stderr := &epdStderrBuffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		if dupFile != nil {
			_ = dupFile.Close()
		}
		return nil, fmt.Errorf("start epd session: %w", err)
	}
	var dupCloser io.Closer
	if dupFile != nil {
		dupCloser = dupFile
	}
	return newEPDSessionFromPipes(stdin, stdout, cmd.Wait, stderr, dupCloser)
}

func newEPDSessionFromPipes(stdin io.WriteCloser, stdout io.ReadCloser, wait func() error, stderr *epdStderrBuffer, dupLease io.Closer) (*epdSession, error) {
	if stdin == nil || stdout == nil {
		if dupLease != nil {
			_ = dupLease.Close()
		}
		return nil, errors.New("epd session requires stdin and stdout pipes")
	}
	if stderr == nil {
		stderr = &epdStderrBuffer{}
	}
	s := &epdSession{
		stdin:    stdin,
		stdout:   stdout,
		wait:     wait,
		stderr:   stderr,
		dupLease: dupLease,
	}
	if err := s.roundTrip(epdOpPing, 0, 0, nil); err != nil {
		_ = s.close()
		return nil, fmt.Errorf("epd session ping: %w", err)
	}
	return s, nil
}

func writeAll(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

func encodeEPDHeader(op, flags uint16, arg0 uint32, payloadLen uint32) [16]byte {
	var hdr [16]byte
	copy(hdr[0:4], epdReqMagic)
	binary.LittleEndian.PutUint16(hdr[4:6], op)
	binary.LittleEndian.PutUint16(hdr[6:8], flags)
	binary.LittleEndian.PutUint32(hdr[8:12], arg0)
	binary.LittleEndian.PutUint32(hdr[12:16], payloadLen)
	return hdr
}

func (s *epdSession) roundTrip(op, flags uint16, arg0 uint32, payload []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("epd session closed")
	}
	hdr := encodeEPDHeader(op, flags, arg0, uint32(len(payload)))
	if err := writeAll(s.stdin, hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if err := writeAll(s.stdin, payload); err != nil {
			return err
		}
	}
	var rep [8]byte
	if _, err := io.ReadFull(s.stdout, rep[:]); err != nil {
		if msg := s.stderr.String(); msg != "" {
			return fmt.Errorf("epd session read: %w (%s)", err, msg)
		}
		return fmt.Errorf("epd session read: %w", err)
	}
	if string(rep[0:4]) != epdRepMagic {
		return fmt.Errorf("epd session bad reply magic: %q", string(rep[0:4]))
	}
	status := int32(binary.LittleEndian.Uint32(rep[4:8]))
	if status != 0 {
		return fmt.Errorf("epd op %d failed: status %d", op, status)
	}
	return nil
}

func (s *epdSession) drawFastBW(f frame, forceInitialWhite bool) error {
	var flags uint16
	if forceInitialWhite {
		flags = 1
	}
	return s.roundTrip(epdOpFastBW, flags, 0, f[:])
}

func (s *epdSession) close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	hdr := encodeEPDHeader(epdOpHandoff, 0, 0, 0)
	if err := writeAll(s.stdin, hdr[:]); err == nil {
		var rep [8]byte
		_, _ = io.ReadFull(s.stdout, rep[:])
	}
	_ = s.stdin.Close()
	_ = s.stdout.Close()
	wait := s.wait
	dupLease := s.dupLease
	s.dupLease = nil
	s.mu.Unlock()

	var waitErr error
	if wait != nil {
		waitErr = wait()
	}
	if dupLease != nil {
		_ = dupLease.Close()
	}
	return waitErr
}
