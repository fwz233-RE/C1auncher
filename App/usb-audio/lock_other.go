//go:build !linux

package main

import "os"

type audioLockFile struct {
	file *os.File
	path string
}

func acquireAudioLock(path string) (audioLock, error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	return &audioLockFile{file: file, path: path}, nil
}

func (l *audioLockFile) Close() error {
	closeErr := l.file.Close()
	removeErr := os.Remove(l.path)
	if os.IsNotExist(removeErr) {
		removeErr = nil
	}
	if closeErr != nil {
		return closeErr
	}
	return removeErr
}
