//go:build linux && mipsle

package c1device

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

const (
	epdOpStaticGray32 uint16 = 1
	epdOpFastBW       uint16 = 2
	epdOpDynBegin     uint16 = 3
	epdOpDynFrame     uint16 = 4
	epdOpDynEnd       uint16 = 5
	epdOpPing         uint16 = 6
	epdOpHandoff      uint16 = 7
)

// EPDSession holds a persistent `C1ancher epd session` child process for
// flicker-free multi-page 32-gray browsing, fast differential BW UI, or 30fps
// dynamic grayscale streaming. Always call Close() to hand the display back.
type EPDSession struct {
	mu       sync.Mutex
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	stdout   io.ReadCloser
	dupLease *os.File
	stderr   bytes.Buffer
	closed   bool
}

type EPDSessionOptions struct {
	ResponseTablePath string
	IdleTimeoutMs     int
}

func OpenEPDSession(opts EPDSessionOptions) (*EPDSession, error) {
	args := []string{"epd", "session"}
	if opts.ResponseTablePath != "" {
		args = append(args, "--response-table", opts.ResponseTablePath)
	}
	if opts.IdleTimeoutMs >= 200 {
		args = append(args, "--idle-timeout-ms", strconv.Itoa(opts.IdleTimeoutMs))
	}

	var dupFile *os.File
	var extraFiles []*os.File
	if rawFD := strings.TrimSpace(os.Getenv("C1_APP_LEASE_FD")); rawFD != "" {
		if leaseFD, err := strconv.Atoi(rawFD); err == nil && leaseFD >= 0 {
			if dupFD, dupErr := unix.Dup(leaseFD); dupErr == nil {
				dupFile = os.NewFile(uintptr(dupFD), "c1-app-lease")
				extraFiles = append(extraFiles, dupFile)
				args = append(args, "--lease-fd", "3")
			}
		}
	}

	cmd := exec.Command(epdBinaryPath(), args...)
	cmd.ExtraFiles = extraFiles
	stdin, err := cmd.StdinPipe()
	if err != nil {
		if dupFile != nil {
			_ = dupFile.Close()
		}
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		if dupFile != nil {
			_ = dupFile.Close()
		}
		return nil, err
	}
	s := &EPDSession{cmd: cmd, stdin: stdin, stdout: stdout, dupLease: dupFile}
	cmd.Stderr = &s.stderr
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		if dupFile != nil {
			_ = dupFile.Close()
		}
		return nil, fmt.Errorf("start c1epd session: %w", err)
	}
	if err := s.roundTrip(epdOpPing, 0, 0, nil); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func (s *EPDSession) roundTrip(op, flags uint16, arg0 uint32, payload []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return fmt.Errorf("epd session closed")
	}
	var hdr [16]byte
	copy(hdr[0:4], "C1E1")
	binary.LittleEndian.PutUint16(hdr[4:6], op)
	binary.LittleEndian.PutUint16(hdr[6:8], flags)
	binary.LittleEndian.PutUint32(hdr[8:12], arg0)
	binary.LittleEndian.PutUint32(hdr[12:16], uint32(len(payload)))
	if _, err := s.stdin.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := s.stdin.Write(payload); err != nil {
			return err
		}
	}
	var rep [8]byte
	if _, err := io.ReadFull(s.stdout, rep[:]); err != nil {
		msg := strings.TrimSpace(s.stderr.String())
		if msg != "" {
			return fmt.Errorf("epd session read: %w (%s)", err, msg)
		}
		return err
	}
	if string(rep[0:4]) != "C1R1" {
		return fmt.Errorf("epd session bad reply magic")
	}
	status := int32(binary.LittleEndian.Uint32(rep[4:8]))
	if status != 0 {
		return fmt.Errorf("epd op %d failed: %d", op, status)
	}
	return nil
}

func (s *EPDSession) DrawStaticGray32(ranks Gray32Frame, opts GrayOptions) error {
	flags := uint16(opts.Clear) & 3
	if reg, ok := NormalizeGrayRegion(opts.Region); ok {
		flags |= 4
		var payload [Gray32Bytes + 8]byte
		copy(payload[:Gray32Bytes], ranks[:])
		binary.LittleEndian.PutUint16(payload[Gray32Bytes+0:Gray32Bytes+2], uint16(reg.Min.X))
		binary.LittleEndian.PutUint16(payload[Gray32Bytes+2:Gray32Bytes+4], uint16(reg.Min.Y))
		binary.LittleEndian.PutUint16(payload[Gray32Bytes+4:Gray32Bytes+6], uint16(reg.Max.X))
		binary.LittleEndian.PutUint16(payload[Gray32Bytes+6:Gray32Bytes+8], uint16(reg.Max.Y))
		return s.roundTrip(epdOpStaticGray32, flags, 0, payload[:])
	}
	return s.roundTrip(epdOpStaticGray32, flags, 0, ranks[:])
}

func (s *EPDSession) DrawFastBW(frame Frame, forceInitialWhite bool) error {
	var flags uint16
	if forceInitialWhite {
		flags = 1
	}
	return s.roundTrip(epdOpFastBW, flags, 0, frame[:])
}

func (s *EPDSession) BeginDynamic(nativeClear bool) error {
	var flags uint16
	if nativeClear {
		flags = 1
	}
	return s.roundTrip(epdOpDynBegin, flags, 0, nil)
}

func (s *EPDSession) DrawDynamicFrame(ranks Gray32Frame, targetDelayUs uint32) error {
	return s.roundTrip(epdOpDynFrame, 0, targetDelayUs, ranks[:])
}

func (s *EPDSession) EndDynamic() error {
	return s.roundTrip(epdOpDynEnd, 0, 0, nil)
}

func (s *EPDSession) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()

	var hdr [16]byte
	copy(hdr[0:4], "C1E1")
	binary.LittleEndian.PutUint16(hdr[4:6], epdOpHandoff)
	_, _ = s.stdin.Write(hdr[:])
	var rep [8]byte
	_, _ = io.ReadFull(s.stdout, rep[:])
	_ = s.stdin.Close()
	_ = s.stdout.Close()
	err := s.cmd.Wait()
	if s.dupLease != nil {
		_ = s.dupLease.Close()
		s.dupLease = nil
	}
	return err
}
