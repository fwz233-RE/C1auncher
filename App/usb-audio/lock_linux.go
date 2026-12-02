//go:build linux

package main

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

type audioLockFile struct {
	file *os.File
	path string
}

func acquireAudioLock(path string) (audioLock, error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, err
	}
	return &audioLockFile{file: file, path: path}, nil
}

func (l *audioLockFile) Close() error {
	// The service has released the gadget before closing this lock. Remove the
	// pathname while this descriptor is still locked, then unlock it; a new
	// instance can create the pathname only after the old instance is cleaned up.
	removeErr := os.Remove(l.path)
	if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
		removeErr = errors.Join(errors.New("remove lock file"), removeErr)
	}
	unlockErr := unix.Flock(int(l.file.Fd()), unix.LOCK_UN)
	closeErr := l.file.Close()
	return errors.Join(removeErr, unlockErr, closeErr)
}
