//go:build linux

package c1device

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type linuxIMEConn struct {
	fd int
}

func verifyIMESocketPath(path string) error {
	if path == "" || path[0] != '/' || len(path) >= 108 {
		return ErrIMEUnavailable
	}
	euid := uint32(os.Geteuid())
	parent := filepath.Dir(path)

	var parentStat unix.Stat_t
	if err := unix.Lstat(parent, &parentStat); err != nil {
		return fmt.Errorf("%w: %v", ErrIMEUnavailable, err)
	}
	if parentStat.Mode&unix.S_IFMT != unix.S_IFDIR || parentStat.Uid != euid || parentStat.Mode&0o777 != 0o700 {
		return fmt.Errorf("%w: untrusted socket directory permissions", ErrIMEUnavailable)
	}

	var sockStat unix.Stat_t
	if err := unix.Lstat(path, &sockStat); err != nil {
		return fmt.Errorf("%w: %v", ErrIMEUnavailable, err)
	}
	if sockStat.Mode&unix.S_IFMT != unix.S_IFSOCK || sockStat.Uid != euid || sockStat.Mode&0o777 != 0o600 {
		return fmt.Errorf("%w: untrusted socket permissions", ErrIMEUnavailable)
	}
	return nil
}

func imeSocketPresent(path string) bool {
	return verifyIMESocketPath(path) == nil
}

func openIMEConn(path string) (imeConn, error) {
	if err := verifyIMESocketPath(path); err != nil {
		return nil, err
	}
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrIMEUnavailable, err)
	}
	if err := unix.Connect(fd, &unix.SockaddrUnix{Name: path}); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("%w: %v", ErrIMEUnavailable, err)
	}
	ucred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil || ucred.Uid != uint32(os.Geteuid()) {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("%w: peer uid mismatch", ErrIMEUnavailable)
	}
	return &linuxIMEConn{fd: fd}, nil
}

func pollFD(fd int, events int16, deadline time.Time) error {
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return ErrIMETimeout
		}
		ms := int(remaining.Milliseconds())
		if ms <= 0 {
			ms = 1
		}
		fds := []unix.PollFd{{Fd: int32(fd), Events: events}}
		n, err := unix.Poll(fds, ms)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrIMETimeout
		}
		if fds[0].Revents&(unix.POLLERR|unix.POLLNVAL) != 0 {
			return ErrIMEUnavailable
		}
		if fds[0].Revents&events != 0 || fds[0].Revents&unix.POLLHUP != 0 {
			return nil
		}
	}
}

func (c *linuxIMEConn) WritePacket(pkt []byte, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := unix.Sendmsg(c.fd, pkt, nil, nil, unix.MSG_NOSIGNAL|unix.MSG_DONTWAIT)
		if err == nil {
			return nil
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EWOULDBLOCK) {
			if err := pollFD(c.fd, unix.POLLOUT, deadline); err != nil {
				return err
			}
			continue
		}
		return fmt.Errorf("%w: %v", ErrIMEUnavailable, err)
	}
}

func (c *linuxIMEConn) ReadPacket(buf []byte, timeout time.Duration) (int, error) {
	deadline := time.Now().Add(timeout)
	for {
		n, _, flags, _, err := unix.Recvmsg(c.fd, buf, nil, unix.MSG_DONTWAIT)
		if err == nil {
			if n == 0 {
				return 0, ErrIMEUnavailable
			}
			if flags&unix.MSG_TRUNC != 0 {
				return 0, ErrIMEProtocol
			}
			return n, nil
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EWOULDBLOCK) {
			if err := pollFD(c.fd, unix.POLLIN, deadline); err != nil {
				return 0, err
			}
			continue
		}
		return 0, fmt.Errorf("%w: %v", ErrIMEUnavailable, err)
	}
}

func (c *linuxIMEConn) Close() error {
	if c.fd < 0 {
		return nil
	}
	fd := c.fd
	c.fd = -1
	return unix.Close(fd)
}
