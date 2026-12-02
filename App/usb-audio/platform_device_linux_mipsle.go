//go:build linux && mipsle

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"sync"

	"golang.org/x/sys/unix"
)

const (
	epaperDevice     = "/dev/epaper_lcd"
	epaperRoot       = "/sys/devices/platform/e0266a128/epaper/"
	displayLeasePath = "/dev/shm/c1ancher-external-app.lock"
	inputEventSize   = 16
)

type inputDevice struct {
	path string
	fd   int
}

type devicePlatform struct {
	display   int
	lease     int
	inputs    []inputDevice
	output    chan keyInput
	stop      chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

func acquireDisplayLease() (int, error) {
	var expected unix.Stat_t
	if err := unix.Lstat(displayLeasePath, &expected); err == nil {
		if expected.Mode&unix.S_IFMT != unix.S_IFREG || expected.Uid != uint32(os.Geteuid()) || expected.Mode&0777 != 0600 || expected.Nlink != 1 {
			return -1, errors.New("invalid display lease")
		}
		entries, _ := os.ReadDir("/proc/self/fd")
		for _, entry := range entries {
			fd, err := strconv.Atoi(entry.Name())
			if err != nil || fd < 3 {
				continue
			}
			var st unix.Stat_t
			if unix.Fstat(fd, &st) == nil && st.Ino == expected.Ino && st.Dev == expected.Dev {
				if err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
					return -1, err
				}
				unix.CloseOnExec(fd)
				return fd, nil
			}
		}
	} else if !errors.Is(err, unix.ENOENT) {
		return -1, err
	}
	fd, err := unix.Open(displayLeasePath, unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return -1, err
	}
	if err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = unix.Close(fd)
		return -1, fmt.Errorf("another app owns the display: %w", err)
	}
	return fd, nil
}

func openPlatform() (*devicePlatform, error) {
	lease, err := acquireDisplayLease()
	if err != nil {
		return nil, err
	}
	display, err := unix.Open(epaperDevice, unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		_ = unix.Close(lease)
		return nil, err
	}
	p := &devicePlatform{display: display, lease: lease, output: make(chan keyInput, 16), stop: make(chan struct{}), done: make(chan struct{})}
	p.inputs = openInputs()
	if len(p.inputs) == 0 {
		_ = unix.Close(display)
		_ = unix.Close(lease)
		return nil, errors.New("no input devices available")
	}
	for _, input := range p.inputs {
		if input.path != "/dev/input/event0" {
			continue
		}
		if err := grabInput(input.fd); err != nil {
			for _, opened := range p.inputs {
				_ = unix.Close(opened.fd)
			}
			_ = unix.Close(display)
			_ = unix.Close(lease)
			return nil, err
		}
	}
	go p.readInput()
	return p, nil
}

func (p *devicePlatform) draw(next frame, full bool) error {
	if full {
		if err := writeControl("fast_refresh_only", "0"); err != nil {
			return err
		}
	}
	count, err := unix.Write(p.display, next[:])
	if err != nil {
		return err
	}
	if count != len(next) {
		return io.ErrShortWrite
	}
	if full {
		if err := writeControl("refresh", "1"); err != nil {
			return err
		}
		if err := writeControl("fast_refresh_only", "1"); err != nil {
			return err
		}
	}
	return nil
}

func (p *devicePlatform) events() <-chan keyInput { return p.output }

func (p *devicePlatform) close() {
	p.closeOnce.Do(func() {
		close(p.stop)
		<-p.done
		_ = unix.Close(p.display)
		_ = unix.Close(p.lease)
	})
}

func (p *devicePlatform) readInput() {
	defer close(p.done)
	defer close(p.output)

	// Each input is independent. Remove a failed descriptor and keep polling
	// the remaining devices so one unplugged device cannot stop the app.
	inputs := make([]int, len(p.inputs))
	for i, input := range p.inputs {
		inputs[i] = input.fd
	}
	defer func() {
		for _, fd := range inputs {
			_ = unix.Close(fd)
		}
		p.inputs = nil
	}()
	buffer := make([]byte, inputEventSize*16)
	for len(inputs) > 0 {
		select {
		case <-p.stop:
			return
		default:
		}
		polls := make([]unix.PollFd, len(inputs))
		for i, fd := range inputs {
			polls[i] = unix.PollFd{Fd: int32(fd), Events: unix.POLLIN}
		}
		count, err := unix.Poll(polls, 250)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return
		}
		if count == 0 {
			continue
		}
		for i := len(polls) - 1; i >= 0; i-- {
			poll := polls[i]
			if poll.Revents&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL) != 0 {
				_ = unix.Close(inputs[i])
				inputs = append(inputs[:i], inputs[i+1:]...)
				continue
			}
			if poll.Revents&unix.POLLIN == 0 {
				continue
			}
			read, readErr := unix.Read(inputs[i], buffer)
			if readErr == unix.EAGAIN || readErr == unix.EINTR {
				continue
			}
			if readErr != nil || read == 0 {
				_ = unix.Close(inputs[i])
				inputs = append(inputs[:i], inputs[i+1:]...)
				continue
			}
			for offset := 0; offset+inputEventSize <= read; offset += inputEventSize {
				if binary.LittleEndian.Uint16(buffer[offset+8:offset+10]) != 1 {
					continue
				}
				code := binary.LittleEndian.Uint16(buffer[offset+10 : offset+12])
				value := binary.LittleEndian.Uint32(buffer[offset+12 : offset+16])
				event, ok := deviceKeyEvent(code, value)
				if !ok {
					continue
				}
				select {
				case p.output <- event:
				case <-p.stop:
					return
				}
			}
		}
	}
}

func deviceKey(code uint16) (keyInput, bool) {
	return deviceKeyEvent(code, 1)
}

func deviceKeyEvent(code uint16, value uint32) (keyInput, bool) {
	if code == 102 || code == 158 {
		if value != 1 {
			return keyInput{}, false
		}
		return keyInput{name: "BACK", exit: true}, true
	}
	if code == 14 || code == 111 {
		if value != 1 {
			return keyInput{}, false
		}
		return keyInput{name: "BACKSPACE", exit: true}, true
	}
	if code == 143 || code == 116 {
		return keyInput{}, false
	}
	if code == 114 || code == 115 {
		if value != 1 && value != 2 {
			return keyInput{}, false
		}
		if code == 114 {
			return keyInput{name: "VOLUMEDOWN"}, true
		}
		return keyInput{name: "VOLUMEUP"}, true
	}
	if value != 1 {
		return keyInput{}, false
	}
	names := map[uint16]string{
		28: "ENTER", 352: "ENTER", 57: "SPACE",
		16: "Q", 17: "W", 18: "E", 19: "R", 20: "T",
	}
	name, ok := names[code]
	return keyInput{name: name}, ok
}

const evIOCGrab = 0x80044590

func grabInput(fd int) error {
	if err := unix.IoctlSetInt(fd, evIOCGrab, 1); err != nil {
		return errors.New("grab matrix keyboard: " + err.Error())
	}
	return nil
}

func openInputs() []inputDevice {
	var result []inputDevice
	for _, path := range []string{"/dev/input/event0", "/dev/input/event1"} {
		fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err == nil {
			result = append(result, inputDevice{path: path, fd: fd})
		}
	}
	return result
}

func writeControl(name, value string) error {
	fd, err := unix.Open(epaperRoot+name, unix.O_WRONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	count, writeErr := unix.Write(fd, []byte(value))
	closeErr := unix.Close(fd)
	if writeErr != nil {
		return writeErr
	}
	if count != len(value) {
		return io.ErrShortWrite
	}
	return closeErr
}
