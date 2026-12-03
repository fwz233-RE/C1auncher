//go:build linux && mipsle

package main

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

const defaultEPDBinary = "/usr/data/c1/bin/C1ancher"

const (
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

// probeEPD runs read-only `C1ancher epd probe` to detect 2.10.0+/2.10.1+ EPD support.
func probeEPD() bool {
	out, err := exec.Command(epdBinaryPath(), "epd", "probe").Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), "supported=1")
}

type deviceEPDSession struct {
	mu       sync.Mutex
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	stdout   io.ReadCloser
	dupLease *os.File
	stderr   bytes.Buffer
	closed   bool
}

// openDeviceEPDSession spawns `C1ancher epd session` without `--response-table`
// so C1ancher 2.10.1+ automatically loads its built-in pixel response table on
// first DYN_BEGIN. It forwards leaseFD (or C1_APP_LEASE_FD) as `--lease-fd 3`.
func openDeviceEPDSession(leaseFD int, idleTimeoutMs int) (epdSession, error) {
	args := []string{"epd", "session"}
	if idleTimeoutMs >= 200 {
		args = append(args, "--idle-timeout-ms", strconv.Itoa(idleTimeoutMs))
	}

	var dupFile *os.File
	var extraFiles []*os.File
	if leaseFD < 0 {
		if rawFD := strings.TrimSpace(os.Getenv("C1_APP_LEASE_FD")); rawFD != "" {
			if parsed, err := strconv.Atoi(rawFD); err == nil && parsed >= 0 {
				leaseFD = parsed
			}
		}
	}
	if leaseFD >= 0 {
		if dupFD, dupErr := unix.Dup(leaseFD); dupErr == nil {
			dupFile = os.NewFile(uintptr(dupFD), "c1-app-lease")
			extraFiles = append(extraFiles, dupFile)
			args = append(args, "--lease-fd", "3")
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
	s := &deviceEPDSession{cmd: cmd, stdin: stdin, stdout: stdout, dupLease: dupFile}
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

func (s *deviceEPDSession) roundTrip(op, flags uint16, arg0 uint32, payload []byte) error {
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

func (s *deviceEPDSession) DrawStaticGray32(ranks gray32Frame, clear grayClearMode) error {
	flags := uint16(clear) & 3
	return s.roundTrip(epdOpStaticGray32, flags, 0, ranks[:])
}

func (s *deviceEPDSession) DrawFastBW(f frame, forceInitialWhite bool) error {
	var flags uint16
	if forceInitialWhite {
		flags = 1
	}
	return s.roundTrip(epdOpFastBW, flags, 0, f[:])
}

func (s *deviceEPDSession) BeginDynamic(nativeClear bool) error {
	var flags uint16
	if nativeClear {
		flags = 1
	}
	return s.roundTrip(epdOpDynBegin, flags, 0, nil)
}

func (s *deviceEPDSession) DrawDynamicFrame(ranks gray32Frame, targetDelayUs uint32) error {
	return s.roundTrip(epdOpDynFrame, 0, targetDelayUs, ranks[:])
}

func (s *deviceEPDSession) EndDynamic() error {
	return s.roundTrip(epdOpDynEnd, 0, 0, nil)
}

func (s *deviceEPDSession) Close() error {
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
