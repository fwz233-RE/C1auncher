package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"c1device"
)

// Browsing any ordinary picture must never set or overwrite the lock screen.
func TestPreviewDoesNotChangeWallpaper(t *testing.T) {
	for _, existing := range []bool{false, true} {
		name := "missing"
		if existing {
			name = "existing"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "pic")
			if err := os.MkdirAll(dir, 0755); err != nil {
				t.Fatal(err)
			}
			wallpaper := filepath.Join(dir, wallpaperFileName)
			grayWallpaper := filepath.Join(dir, wallpaperGray32FileName)
			original := bytes.Repeat([]byte{0x55}, c1device.FrameBytes)
			originalGray := bytes.Repeat([]byte{0x0a}, gray32WallpaperBytes)
			if existing {
				if err := os.WriteFile(wallpaper, original, 0644); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(grayWallpaper, originalGray, 0644); err != nil {
					t.Fatal(err)
				}
			}
			for _, filename := range []string{"sample.png", "wallpaper.png"} {
				path := filepath.Join(dir, filename)
				var encoded bytes.Buffer
				if err := png.Encode(&encoded, image.NewGray(image.Rect(0, 0, 10, 10))); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, encoded.Bytes(), 0644); err != nil {
					t.Fatal(err)
				}
				state := pictureState{pictures: []Picture{{Path: path, Name: filename}}, selected: 0, picturesDir: dir}
				state.loadSelected()
				if state.current == nil {
					t.Fatal("picture preview failed")
				}
				// Entering immersive preview and exiting must also never touch wallpapers.
				state.handle(c1device.Event{Key: c1device.KeyOK})
				state.handle(c1device.Event{Key: c1device.KeyBack})
				data, err := os.ReadFile(wallpaper)
				grayData, grayErr := os.ReadFile(grayWallpaper)
				if existing {
					if err != nil || !bytes.Equal(data, original) {
						t.Fatal("preview changed wallpaper.raw")
					}
					if grayErr != nil || !bytes.Equal(grayData, originalGray) {
						t.Fatal("preview changed wallpaper.gray32")
					}
				} else {
					if !os.IsNotExist(err) {
						t.Fatal("preview created wallpaper.raw")
					}
					if !os.IsNotExist(grayErr) {
						t.Fatal("preview created wallpaper.gray32")
					}
				}
			}
		})
	}
}

func TestEncodeGray32WallpaperFormatAndClamp(t *testing.T) {
	var raw c1device.Frame
	for i := range raw {
		raw[i] = byte(i*37 + 13)
	}
	var gray c1device.Gray32Frame
	for i := range gray {
		gray[i] = byte(i % 40) // intentionally includes values > 31
	}
	gray[0] = 0
	gray[1] = 31
	gray[2] = 32
	gray[3] = 255

	encoded := encodeGray32Wallpaper(raw, gray)
	if len(encoded) != 45032 {
		t.Fatalf("encoded length = %d, want 45032", len(encoded))
	}
	if string(encoded[0:6]) != "C1GW01" {
		t.Fatalf("magic = %q, want C1GW01", string(encoded[0:6]))
	}
	if encoded[6] != 0x01 || encoded[7] != 0x00 || binary.LittleEndian.Uint16(encoded[6:8]) != 1 {
		t.Fatalf("version bytes = %x, want 0100", encoded[6:8])
	}
	wantSum := sha256.Sum256(raw[:])
	if !bytes.Equal(encoded[8:40], wantSum[:]) {
		t.Fatalf("sha256 mismatch: got %x want %x", encoded[8:40], wantSum)
	}
	if encoded[40] != 0 || encoded[41] != 31 || encoded[42] != 31 || encoded[43] != 31 {
		t.Fatalf("clamp check failed: got %v", encoded[40:44])
	}
	for i, b := range encoded[40:] {
		if b > 31 {
			t.Fatalf("pixel %d = %d exceeds 31", i, b)
		}
	}
}

func TestSaveWallpaperWithGray32AndCleanup(t *testing.T) {
	dir := t.TempDir()
	var frame c1device.Frame
	for i := range frame {
		frame[i] = byte(i*17 + 3)
	}
	var gray c1device.Gray32Frame
	for i := range gray {
		gray[i] = byte(i % 32)
	}

	if err := saveWallpaperWithGray32(dir, frame, &gray); err != nil {
		t.Fatalf("saveWallpaperWithGray32(gray): %v", err)
	}
	rawBytes, err := os.ReadFile(filepath.Join(dir, wallpaperFileName))
	if err != nil || !bytes.Equal(rawBytes, frame[:]) {
		t.Fatalf("wallpaper.raw mismatch: err=%v len=%d", err, len(rawBytes))
	}
	grayBytes, err := os.ReadFile(filepath.Join(dir, wallpaperGray32FileName))
	if err != nil || len(grayBytes) != 45032 {
		t.Fatalf("wallpaper.gray32 mismatch: err=%v len=%d", err, len(grayBytes))
	}
	if !bytes.Equal(grayBytes, encodeGray32Wallpaper(frame, gray)) {
		t.Fatal("wallpaper.gray32 content differs from encoded payload")
	}
	assertNoWallpaperTempFiles(t, dir)

	// Saving with gray == nil removes the stale regular wallpaper.gray32.
	var frame2 c1device.Frame
	for i := range frame2 {
		frame2[i] = 0xaa
	}
	if err := saveWallpaper(dir, frame2); err != nil {
		t.Fatalf("saveWallpaper(nil gray): %v", err)
	}
	rawBytes, err = os.ReadFile(filepath.Join(dir, wallpaperFileName))
	if err != nil || !bytes.Equal(rawBytes, frame2[:]) {
		t.Fatalf("updated wallpaper.raw mismatch: err=%v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, wallpaperGray32FileName)); !os.IsNotExist(err) {
		t.Fatalf("stale wallpaper.gray32 was not removed: err=%v", err)
	}
	assertNoWallpaperTempFiles(t, dir)

	// Directory at wallpaper.gray32: writing gray must fail and keep wallpaper.raw intact;
	// writing with gray == nil must not remove the non-regular directory.
	grayDir := filepath.Join(dir, wallpaperGray32FileName)
	if err := os.Mkdir(grayDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := saveWallpaperWithGray32(dir, frame, &gray); err == nil {
		t.Fatal("directory wallpaper.gray32 target accepted")
	}
	rawBytes, err = os.ReadFile(filepath.Join(dir, wallpaperFileName))
	if err != nil || !bytes.Equal(rawBytes, frame2[:]) {
		t.Fatal("failed gray32 target check modified existing wallpaper.raw")
	}
	if err := saveWallpaperWithGray32(dir, frame, nil); err != nil {
		t.Fatalf("saveWallpaperWithGray32(nil) failed when wallpaper.gray32 is a directory: %v", err)
	}
	if info, err := os.Lstat(grayDir); err != nil || !info.IsDir() {
		t.Fatalf("non-regular wallpaper.gray32 directory was unexpectedly removed: err=%v", err)
	}
	assertNoWallpaperTempFiles(t, dir)
}

func assertNoWallpaperTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".wallpaper-") && strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("temporary wallpaper file left behind: %s", entry.Name())
		}
	}
}
