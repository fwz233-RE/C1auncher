//go:build linux && mipsle

package c1device

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const defaultEPDBinary = "/usr/data/c1/bin/C1ancher"

func epdBinaryPath() string {
	if custom := strings.TrimSpace(os.Getenv("C1_EPD_BIN")); custom != "" {
		return custom
	}
	return defaultEPDBinary
}

func (platform *devicePlatform) SupportsGray32() bool {
	platform.grayMu.Lock()
	defer platform.grayMu.Unlock()
	if platform.grayChecked {
		return platform.graySupported
	}
	platform.grayChecked = true
	bin := epdBinaryPath()
	cmd := exec.Command(bin, "epd", "probe")
	if err := cmd.Run(); err == nil {
		platform.graySupported = true
	}
	return platform.graySupported
}

func (platform *devicePlatform) DrawGray32(ranks Gray32Frame, opts GrayOptions) error {
	if !platform.SupportsGray32() {
		return fmt.Errorf("hardware gray32 unsupported")
	}
	clearArg := "native"
	switch opts.Clear {
	case GrayClearFastWhite:
		clearArg = "fast"
	case GrayClearNone:
		clearArg = "none"
	}

	args := []string{"epd", "static", "--clear", clearArg}
	if reg, ok := NormalizeGrayRegion(opts.Region); ok {
		args = append(args, "--region", fmt.Sprintf("%d,%d,%d,%d", reg.Min.X, reg.Min.Y, reg.Max.X, reg.Max.Y))
	}
	var extraFiles []*os.File
	var dupFile *os.File
	if rawFD := strings.TrimSpace(os.Getenv("C1_APP_LEASE_FD")); rawFD != "" {
		if leaseFD, err := strconv.Atoi(rawFD); err == nil && leaseFD >= 0 {
			if dupFD, dupErr := unix.Dup(leaseFD); dupErr == nil {
				dupFile = os.NewFile(uintptr(dupFD), "c1-app-lease")
				extraFiles = append(extraFiles, dupFile)
				args = append(args, "--lease-fd", "3")
			}
		}
	}
	if dupFile != nil {
		defer dupFile.Close()
	}

	cmd := exec.Command(epdBinaryPath(), args...)
	cmd.Stdin = bytes.NewReader(ranks[:])
	cmd.ExtraFiles = extraFiles
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("c1epd static: %w (%s)", err, msg)
		}
		return fmt.Errorf("c1epd static: %w", err)
	}

	// Next kernel BW draw must force a full refresh to resync 0x24/0x26 planes.
	platform.ready = false
	platform.usedGray = true
	return nil
}
