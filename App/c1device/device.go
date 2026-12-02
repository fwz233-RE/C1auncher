package c1device

import "image"

const (
	DisplayWidth  = 296
	DisplayHeight = 152
	FrameBytes    = DisplayWidth * (DisplayHeight / 8)
	Gray32Bytes   = DisplayWidth * DisplayHeight
)

type Frame [FrameBytes]byte

// Gray32Frame holds 296x152 per-pixel grayscale ranks in row-major order:
// 0 = pure white, 31 = pure black.
type Gray32Frame [Gray32Bytes]byte

type GrayClearMode uint8

const (
	GrayClearNative GrayClearMode = iota
	GrayClearFastWhite
	GrayClearNone
)

type GrayOptions struct {
	Clear  GrayClearMode
	Region *image.Rectangle
}

// NormalizeGrayRegion intersects r with the 296x152 panel bounds and returns
// whether the resulting region is a valid non-empty sub-rectangle.
func NormalizeGrayRegion(r *image.Rectangle) (image.Rectangle, bool) {
	if r == nil {
		return image.Rectangle{}, false
	}
	clamped := r.Canon().Intersect(image.Rect(0, 0, DisplayWidth, DisplayHeight))
	if clamped.Empty() {
		return image.Rectangle{}, false
	}
	return clamped, true
}

type Gray32Platform interface {
	SupportsGray32() bool
	DrawGray32(Gray32Frame, GrayOptions) error
}

type Key uint8

const (
	KeyUnknown Key = iota
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyOK
	KeyBack
	KeyPause
	KeyVolumeDown
	KeyVolumeUp
	KeyRune
)

type Event struct {
	Key    Key
	Rune   rune
	Repeat bool
}

type Platform interface {
	Draw(Frame, bool) error
	Events() <-chan Event
	Close() error
}
