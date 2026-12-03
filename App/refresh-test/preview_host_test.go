//go:build !linux || !mipsle

package main

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestHostPreview(t *testing.T) {
	old := createDisplay
	createDisplay = func() (display, error) { t.Fatal("preview opened display"); return nil, nil }
	defer func() { createDisplay = old }()
	for _, backendName := range []string{"kernel", "fast_bw", "gray32", "dyn32"} {
		for _, pattern := range []string{"move", "flip", "scene"} {
			path := filepath.Join(t.TempDir(), "preview-"+backendName+"-"+pattern+".png")
			if err := run([]string{"--preview", path, "--backend", backendName, "--pattern", pattern}); err != nil {
				t.Fatalf("backend=%s pattern=%s: %v", backendName, pattern, err)
			}
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			img, err := png.Decode(f)
			_ = f.Close()
			if err != nil {
				t.Fatal(err)
			}
			if img.Bounds().Dx() != width*3 || img.Bounds().Dy() != height*3 {
				t.Fatal(img.Bounds())
			}
			if backendName == "gray32" || backendName == "dyn32" {
				// Verify intermediate grayscale levels exist (not just 0 and 255).
				grayImg, ok := img.(*image.Gray)
				if !ok {
					t.Fatalf("expected *image.Gray for %s", backendName)
				}
				seenMid := false
				for _, px := range grayImg.Pix {
					if px > 10 && px < 245 {
						seenMid = true
						break
					}
				}
				if !seenMid {
					t.Fatalf("expected intermediate grayscale values in %s/%s preview", backendName, pattern)
				}
			}
		}
	}
}
func TestHelpPreview(t *testing.T) {
	if err := writePreview(filepath.Join(t.TempDir(), "help.png"), helpFrame()); err != nil {
		t.Fatal(err)
	}
}
