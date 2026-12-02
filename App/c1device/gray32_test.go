package c1device

import (
	"image"
	"image/color"
	"testing"
)

func TestCanvasDrawImageGrayAndQuantize(t *testing.T) {
	src := image.NewGray(image.Rect(0, 0, DisplayWidth, DisplayHeight))
	for y := 0; y < DisplayHeight; y++ {
		for x := 0; x < DisplayWidth; x++ {
			lum := uint8(x * 255 / (DisplayWidth - 1))
			src.SetGray(x, y, color.Gray{Y: lum})
		}
	}

	canvas := NewCanvas()
	canvas.DrawImageGray(src, image.Rect(0, 0, DisplayWidth, DisplayHeight))
	ranks := canvas.Gray32Frame()

	// x=0 has lum=0 (black) -> rank 31; x=DisplayWidth-1 has lum=255 (white) -> rank 0.
	if got := ranks[0]; got != 31 {
		t.Fatalf("black pixel rank=%d want 31", got)
	}
	if got := ranks[DisplayWidth-1]; got != 0 {
		t.Fatalf("white pixel rank=%d want 0", got)
	}
	// Monotonic non-increasing across x, and all values strictly in [0, 31].
	for x := 1; x < DisplayWidth; x++ {
		if ranks[x] > 31 {
			t.Fatalf("rank out of bounds at x=%d: %d", x, ranks[x])
		}
		if ranks[x] > ranks[x-1] {
			t.Fatalf("non-monotonic gray rank at x=%d: prev=%d cur=%d", x, ranks[x-1], ranks[x])
		}
	}
}

func TestCanvasGray32WhiteBackground(t *testing.T) {
	canvas := NewCanvas()
	ranks := canvas.Gray32Frame()
	for i, r := range ranks {
		if r != 0 {
			t.Fatalf("cleared canvas pixel %d rank=%d want 0", i, r)
		}
	}
}

func TestNormalizeGrayRegion(t *testing.T) {
	if _, ok := NormalizeGrayRegion(nil); ok {
		t.Fatal("nil region should not be active")
	}
	outside := image.Rect(300, 160, 320, 180)
	if _, ok := NormalizeGrayRegion(&outside); ok {
		t.Fatal("out-of-bounds region should not be active")
	}
	oversized := image.Rect(-10, 20, 400, 200)
	got, ok := NormalizeGrayRegion(&oversized)
	if !ok || got != image.Rect(0, 20, DisplayWidth, DisplayHeight) {
		t.Fatalf("clamped region = %v (%v)", got, ok)
	}
}
