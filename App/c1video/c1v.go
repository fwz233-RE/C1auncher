package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"c1device"
)

const (
	c1vHeaderBytes = 20
	c1vMaxFrames   = 1000000
)

type VideoItem struct {
	Name string
	Path string
}

type C1VReader struct {
	file   *os.File
	Frames uint32
	FPS    uint32
}

func OpenC1V(path string) (*C1VReader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	var hdr [c1vHeaderBytes]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("read C1V1 header: %w", err)
	}
	if string(hdr[0:4]) != "C1V1" {
		_ = f.Close()
		return nil, fmt.Errorf("invalid C1V1 magic")
	}
	width := binary.LittleEndian.Uint32(hdr[4:8])
	height := binary.LittleEndian.Uint32(hdr[8:12])
	fps := binary.LittleEndian.Uint32(hdr[12:16])
	frames := binary.LittleEndian.Uint32(hdr[16:20])
	if width != c1device.DisplayWidth || height != c1device.DisplayHeight ||
		fps == 0 || fps > 60 || frames == 0 || frames > c1vMaxFrames {
		_ = f.Close()
		return nil, fmt.Errorf("unsupported C1V1 parameters: %dx%d %dfps frames=%d", width, height, fps, frames)
	}
	expectedSize := int64(c1vHeaderBytes) + int64(frames)*int64(c1device.Gray32Bytes)
	if info.Size() != expectedSize {
		_ = f.Close()
		return nil, fmt.Errorf("C1V1 size mismatch: got %d want %d", info.Size(), expectedSize)
	}
	return &C1VReader{file: f, Frames: frames, FPS: fps}, nil
}

func (r *C1VReader) ReadFrame(index uint32, dst *c1device.Gray32Frame) error {
	if index >= r.Frames {
		return io.EOF
	}
	off := int64(c1vHeaderBytes) + int64(index)*int64(c1device.Gray32Bytes)
	if _, err := r.file.Seek(off, io.SeekStart); err != nil {
		return err
	}
	_, err := io.ReadFull(r.file, dst[:])
	return err
}

func (r *C1VReader) Close() error {
	if r.file == nil {
		return nil
	}
	err := r.file.Close()
	r.file = nil
	return err
}

func scanVideoDirectories(roots []string) []VideoItem {
	seen := map[string]bool{}
	var items []VideoItem
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if !strings.EqualFold(filepath.Ext(name), ".c1v") {
				continue
			}
			full := filepath.Join(root, name)
			if seen[full] {
				continue
			}
			seen[full] = true
			items = append(items, VideoItem{Name: name, Path: full})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items
}

func clampSeek(current uint32, delta int, total uint32) uint32 {
	if total == 0 {
		return 0
	}
	next := int64(current) + int64(delta)
	if next < 0 {
		return 0
	}
	if next >= int64(total) {
		return total - 1
	}
	return uint32(next)
}
