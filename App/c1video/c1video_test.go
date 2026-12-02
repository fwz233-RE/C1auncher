package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"c1device"
)

func writeSampleC1V(t *testing.T, dir, name string, frames uint32) string {
	t.Helper()
	path := filepath.Join(dir, name)
	buf := make([]byte, c1vHeaderBytes+int(frames)*c1device.Gray32Bytes)
	copy(buf[0:4], "C1V1")
	binary.LittleEndian.PutUint32(buf[4:8], c1device.DisplayWidth)
	binary.LittleEndian.PutUint32(buf[8:12], c1device.DisplayHeight)
	binary.LittleEndian.PutUint32(buf[12:16], 30)
	binary.LittleEndian.PutUint32(buf[16:20], frames)
	for f := uint32(0); f < frames; f++ {
		off := c1vHeaderBytes + int(f)*c1device.Gray32Bytes
		buf[off] = byte((f + 1) % 32)
	}
	if err := os.WriteFile(path, buf, 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestC1VReaderAndScan(t *testing.T) {
	dir := t.TempDir()
	p1 := writeSampleC1V(t, dir, "b.c1v", 3)
	_ = writeSampleC1V(t, dir, "a.c1v", 2)
	_ = os.WriteFile(filepath.Join(dir, "ignore.txt"), []byte("hi"), 0644)

	items := scanVideoDirectories([]string{dir, dir})
	if len(items) != 2 || items[0].Name != "a.c1v" || items[1].Name != "b.c1v" {
		t.Fatalf("unexpected scan items: %+v", items)
	}

	r, err := OpenC1V(p1)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if r.Frames != 3 || r.FPS != 30 {
		t.Fatalf("unexpected header: frames=%d fps=%d", r.Frames, r.FPS)
	}
	var f c1device.Gray32Frame
	if err := r.ReadFrame(2, &f); err != nil {
		t.Fatal(err)
	}
	if f[0] != 3 {
		t.Fatalf("frame[2][0]=%d want 3", f[0])
	}
}

func TestClampSeek(t *testing.T) {
	if got := clampSeek(50, -150, 300); got != 0 {
		t.Fatalf("got %d want 0", got)
	}
	if got := clampSeek(200, 150, 300); got != 299 {
		t.Fatalf("got %d want 299", got)
	}
	if got := clampSeek(100, 50, 300); got != 150 {
		t.Fatalf("got %d want 150", got)
	}
}
