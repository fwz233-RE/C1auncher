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
	// Keep the lockfile pathname in place on tmpfs so two instances never race
	// across different inodes after an unlink-before-unlock window.
	unlockErr := unix.Flock(int(l.file.Fd()), unix.LOCK_UN)
	closeErr := l.file.Close()
	return errors.Join(unlockErr, closeErr)
}
