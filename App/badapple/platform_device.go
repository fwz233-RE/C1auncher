//go:build linux && mipsle

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"c1device"
	"golang.org/x/sys/unix"
)

const controls = "/sys/devices/platform/e0266a128/epaper/"
const leasePath = "/dev/shm/c1ancher-external-app.lock"
const modePath = "/dev/shm/c1ancher-external-app.mode"
const modeGuard = "/dev/shm/c1ancher-external-app.mode-guard"
const evIOCGrab = 0x80044590 // MIPS _IOW('E', 0x90, int)

func openDisplay() (display, error) {
	if d, err := openEPDDisplay(); err == nil {
		return d, nil
	}
	return openLegacyDisplay()
}

func resolveResponseTablePath() string {
	if custom := strings.TrimSpace(os.Getenv("C1_EPD_RESPONSE_TABLE")); custom != "" {
		if info, err := os.Stat(custom); err == nil && info.Mode().IsRegular() {
			return custom
		}
		return ""
	}
	candidates := []string{
		filepath.Join("assets", "pixel_response.bin"),
		"/storage/c1/share/c1epd/pixel_response.bin",
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

type inputReader struct {
	inputs []int
	keys   chan uint16
	stop   chan struct{}
	done   chan struct{}
}

func startInputReader() (*inputReader, error) {
	ir := &inputReader{
		keys: make(chan uint16, 32),
		stop: make(chan struct{}),
		done: make(chan struct{}),
	}
	for i, path := range []string{"/dev/input/event0", "/dev/input/event1"} {
		fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err != nil {
			for _, openFD := range ir.inputs {
				unix.Close(openFD)
			}
			return nil, err
		}
		ir.inputs = append(ir.inputs, fd)
		// GPIO keys (including power) stay shared with the core.
		if i == 0 {
			if err = unix.IoctlSetInt(fd, evIOCGrab, 1); err != nil {
				for _, openFD := range ir.inputs {
					unix.Close(openFD)
				}
				return nil, err
			}
		}
	}
	go ir.loop()
	return ir, nil
}

func (ir *inputReader) close() {
	close(ir.stop)
	<-ir.done
	for _, fd := range ir.inputs {
		unix.Close(fd)
	}
}

func (ir *inputReader) loop() {
	defer close(ir.done)
	defer close(ir.keys)
	polls := make([]unix.PollFd, len(ir.inputs))
	for i, fd := range ir.inputs {
		polls[i] = unix.PollFd{Fd: int32(fd), Events: unix.POLLIN}
	}
	var buf [16 * 32]byte
	dropped := make([]bool, len(polls))
	for {
		select {
		case <-ir.stop:
			return
		default:
		}
		n, err := unix.Poll(polls, 50)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return
		}
		if n == 0 {
			continue
		}
		for i, p := range polls {
			if p.Revents&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL) != 0 {
				return
			}
			if p.Revents&unix.POLLIN == 0 {
				continue
			}
			n, err = unix.Read(int(p.Fd), buf[:])
			if err == unix.EINTR || err == unix.EAGAIN {
				continue
			}
			if err != nil || n == 0 || n%16 != 0 {
				return
			}
			for off := 0; off < n; off += 16 {
				typ := binary.LittleEndian.Uint16(buf[off+8:])
				code := binary.LittleEndian.Uint16(buf[off+10:])
				value := binary.LittleEndian.Uint32(buf[off+12:])
				if typ == 0 && code == 3 {
					dropped[i] = true
					continue
				}
				if dropped[i] {
					if typ == 0 && code == 0 {
						dropped[i] = false
					}
					continue
				}
				if typ != 1 || value != 1 || code == 143 || code == 116 {
					continue
				}
				select {
				case ir.keys <- code:
				case <-ir.stop:
					return
				}
			}
		}
	}
}

type epdFastBWDisplay struct {
	session   *c1device.EPDSession
	input     *inputReader
	last      frame
	ready     bool
	everDrawn bool
}

type epdDynamicDisplay struct {
	*epdFastBWDisplay
	dynamicActive bool
}

func openEPDDisplay() (display, error) {
	respPath := resolveResponseTablePath()
	var session *c1device.EPDSession
	var err error
	dynamicCapable := false

	if respPath != "" {
		session, err = c1device.OpenEPDSession(c1device.EPDSessionOptions{
			ResponseTablePath: respPath,
			IdleTimeoutMs:     2000,
		})
		if err == nil {
			dynamicCapable = true
		}
	}
	if session == nil {
		session, err = c1device.OpenEPDSession(c1device.EPDSessionOptions{
			IdleTimeoutMs: 2000,
		})
		if err != nil {
			return nil, err
		}
	}

	input, err := startInputReader()
	if err != nil {
		_ = session.Close()
		return nil, err
	}

	base := &epdFastBWDisplay{session: session, input: input}
	if dynamicCapable {
		return &epdDynamicDisplay{epdFastBWDisplay: base}, nil
	}
	return base, nil
}

func (d *epdFastBWDisplay) events() <-chan uint16          { return d.input.keys }
func (d *epdFastBWDisplay) defaultInterval() time.Duration { return 150 * time.Millisecond }
func (d *epdFastBWDisplay) draw(f frame, full bool) error {
	if d.ready && f == d.last && !full {
		return nil
	}
	var err error
	if full {
		err = d.session.DrawStaticGray32(frameToGray32(f), c1device.GrayOptions{Clear: c1device.GrayClearNative})
	} else {
		err = d.session.DrawFastBW(c1device.Frame(f), !d.everDrawn)
	}
	if err != nil {
		return err
	}
	d.last = f
	d.ready = true
	d.everDrawn = true
	return nil
}

func (d *epdFastBWDisplay) close() error {
	d.input.close()
	return d.session.Close()
}

func (d *epdDynamicDisplay) defaultInterval() time.Duration { return 33 * time.Millisecond }

func (d *epdDynamicDisplay) drawDynamic(f frame) error {
	if !d.dynamicActive {
		if err := d.session.BeginDynamic(!d.everDrawn); err != nil {
			return err
		}
		d.dynamicActive = true
		d.everDrawn = true
	}
	if err := d.session.DrawDynamicFrame(frameToGray32(f), 0); err != nil {
		return err
	}
	d.last = f
	d.ready = true
	return nil
}

func (d *epdDynamicDisplay) endDynamic() error {
	if !d.dynamicActive {
		return nil
	}
	d.dynamicActive = false
	return d.session.EndDynamic()
}

func (d *epdDynamicDisplay) draw(f frame, full bool) error {
	if err := d.endDynamic(); err != nil {
		return err
	}
	return d.epdFastBWDisplay.draw(f, full)
}

func (d *epdDynamicDisplay) close() error {
	d.input.close()
	var err error
	if d.dynamicActive {
		d.dynamicActive = false
		err = d.session.EndDynamic()
	}
	return errors.Join(err, d.session.Close())
}

// Legacy fallback for older C1ancher versions without `C1ancher epd session`.
type deviceDisplay struct {
	fd, lease    int
	input        *inputReader
	previousFast string
	last         frame
	ready        bool
}

func secureOpen(path string) (int, error) {
	fd, err := unix.Open(path, unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0600)
	if err != nil {
		return -1, err
	}
	var st unix.Stat_t
	err = unix.Fstat(fd, &st)
	if err == nil && (st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&0777 != 0600 || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1) {
		err = errors.New("invalid application lock file")
	}
	if err != nil {
		unix.Close(fd)
		return -1, err
	}
	return fd, nil
}
func acquireLease() (int, error) {
	fd, err := secureOpen(leasePath)
	if err != nil {
		return -1, err
	}
	var want unix.Stat_t
	if err = unix.Fstat(fd, &want); err != nil {
		unix.Close(fd)
		return -1, err
	}
	// The package manager may pass the exclusive lease across exec.
	entries, _ := os.ReadDir("/proc/self/fd")
	for _, e := range entries {
		inherited, err := strconv.Atoi(e.Name())
		if err != nil || inherited < 3 || inherited == fd {
			continue
		}
		var st unix.Stat_t
		if unix.Fstat(inherited, &st) == nil && st.Dev == want.Dev && st.Ino == want.Ino && unix.Flock(inherited, unix.LOCK_EX|unix.LOCK_NB) == nil {
			unix.Close(fd)
			unix.CloseOnExec(inherited)
			return inherited, nil
		}
	}
	if err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		unix.Close(fd)
		return -1, fmt.Errorf("display already owned: %w", err)
	}
	return fd, nil
}
func setDirectMode() error {
	guard, err := secureOpen(modeGuard)
	if err != nil {
		return err
	}
	defer unix.Close(guard)
	for attempt := 0; ; attempt++ {
		err = unix.Flock(guard, unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			break
		}
		if attempt >= 99 || (err != unix.EAGAIN && err != unix.EINTR) {
			return err
		}
		time.Sleep(time.Millisecond)
	}
	fd, err := secureOpen(modePath)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err = unix.Ftruncate(fd, 0); err != nil {
		return err
	}
	n, err := unix.Write(fd, []byte("direct"))
	if err == nil && n != 6 {
		err = io.ErrShortWrite
	}
	return err
}
func control(name, value string) error { return os.WriteFile(controls+name, []byte(value), 0600) }
func openLegacyDisplay() (display, error) {
	lease, err := acquireLease()
	if err != nil {
		return nil, err
	}
	d := &deviceDisplay{fd: -1, lease: lease}
	fail := func(err error) (display, error) {
		if d.fd >= 0 {
			unix.Close(d.fd)
		}
		unix.Close(lease)
		return nil, err
	}
	if err = setDirectMode(); err != nil {
		return fail(err)
	}
	data, err := os.ReadFile(controls + "fast_refresh_only")
	if err != nil {
		return fail(err)
	}
	d.previousFast = strings.TrimSpace(string(data))
	if d.previousFast != "0" && d.previousFast != "1" {
		return fail(errors.New("unexpected fast_refresh_only value"))
	}
	d.fd, err = unix.Open("/dev/epaper_lcd", unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return fail(err)
	}
	d.input, err = startInputReader()
	if err != nil {
		return fail(err)
	}
	time.Sleep(150 * time.Millisecond) // let the core observe exclusive ownership
	return d, nil
}
func (d *deviceDisplay) events() <-chan uint16          { return d.input.keys }
func (d *deviceDisplay) defaultInterval() time.Duration { return 700 * time.Millisecond }
func (d *deviceDisplay) draw(f frame, full bool) (err error) {
	if d.ready && f == d.last && !full {
		return nil
	}
	full = full || !d.ready
	if full {
		if err = control("fast_refresh_only", "0"); err != nil {
			return err
		}
		defer func() { err = errors.Join(err, control("fast_refresh_only", "1")) }()
	}
	var n int
	for {
		n, err = unix.Write(d.fd, f[:])
		if err != unix.EINTR {
			break
		}
	}
	if err != nil {
		return err
	}
	if n != len(f) {
		return io.ErrShortWrite
	}
	if full {
		if err = control("refresh", "1"); err != nil {
			return err
		}
	}
	d.last = f
	d.ready = true
	return nil
}
func (d *deviceDisplay) close() error {
	d.input.close()
	// Restore the original global refresh policy before yielding the screen.
	err := control("fast_refresh_only", d.previousFast)
	err = errors.Join(err, unix.Close(d.fd), unix.Close(d.lease))
	return err
}
