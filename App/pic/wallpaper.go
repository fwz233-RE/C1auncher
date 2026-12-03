package main

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"c1device"
)

const (
	wallpaperFileName          = "wallpaper.raw"
	wallpaperGray32FileName    = "wallpaper.gray32"
	gray32WallpaperMagic       = "C1GW01"
	gray32WallpaperVersion     = uint16(1)
	gray32WallpaperHeaderBytes = 40
	gray32WallpaperBytes       = gray32WallpaperHeaderBytes + c1device.Gray32Bytes
)

// encodeGray32Wallpaper serializes a 32-level grayscale standby wallpaper
// companion bound to rawFrame via its SHA-256 digest (C1ancher 2.10.2+ format):
//   - 0..5:   ASCII magic "C1GW01"
//   - 6..7:   uint16 LE version (1)
//   - 8..39:  raw SHA-256 of the 5624-byte wallpaper.raw frame
//   - 40..45031: 296x152 row-major grayscale ranks clamped to 0..31 (0=white..31=black)
func encodeGray32Wallpaper(rawFrame c1device.Frame, gray c1device.Gray32Frame) []byte {
	data := make([]byte, gray32WallpaperBytes)
	copy(data[0:6], gray32WallpaperMagic)
	binary.LittleEndian.PutUint16(data[6:8], gray32WallpaperVersion)
	digest := sha256.Sum256(rawFrame[:])
	copy(data[8:40], digest[:])
	for i, rank := range gray {
		if rank > 31 {
			rank = 31
		}
		data[gray32WallpaperHeaderBytes+i] = rank
	}
	return data
}

// Write in the canonical wallpaper directory, not beside a selected image in
// Pictures or a nested album. The old wallpaper survives every pre-rename error.
func saveWallpaper(directory string, frame c1device.Frame) error {
	return saveWallpaperWithGray32(directory, frame, nil)
}

func saveWallpaperWithGray32(directory string, frame c1device.Frame, gray *c1device.Gray32Frame) error {
	info, err := os.Lstat(directory)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("壁纸目录无效")
	}
	rawTarget := filepath.Join(directory, wallpaperFileName)
	if err := checkWallpaperTarget(rawTarget); err != nil {
		return err
	}
	grayTarget := filepath.Join(directory, wallpaperGray32FileName)
	if gray != nil {
		if err := checkWallpaperTarget(grayTarget); err != nil {
			return err
		}
	}
	if err := writeWallpaperFileAtomic(directory, rawTarget, ".wallpaper-*.tmp", frame[:]); err != nil {
		return err
	}
	if gray != nil {
		encoded := encodeGray32Wallpaper(frame, *gray)
		if err := writeWallpaperFileAtomic(directory, grayTarget, ".wallpaper-gray32-*.tmp", encoded); err != nil {
			return err
		}
	} else {
		if err := removeRegularFileIfExists(grayTarget); err != nil {
			return err
		}
	}
	if err := syncWallpaperDirectory(directory); err != nil {
		return fmt.Errorf("壁纸已替换，但目录同步失败: %w", err)
	}
	return nil
}

func checkWallpaperTarget(target string) error {
	if existing, err := os.Lstat(target); err == nil {
		if !existing.Mode().IsRegular() {
			return errors.New("壁纸目标不是普通文件")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return nil
}

func writeWallpaperFileAtomic(directory, target, tempPattern string, data []byte) error {
	if err := checkWallpaperTarget(target); err != nil {
		return err
	}
	file, err := os.CreateTemp(directory, tempPattern)
	if err != nil {
		return err
	}
	name := file.Name()
	defer os.Remove(name)
	defer file.Close()
	if err = file.Chmod(0644); err != nil {
		return err
	}
	if _, err = file.Write(data); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(name, target)
}

func removeRegularFileIfExists(target string) error {
	existing, err := os.Lstat(target)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !existing.Mode().IsRegular() {
		return nil
	}
	if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
