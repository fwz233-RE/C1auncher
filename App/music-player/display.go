package main

import (
	"fmt"
	"image"
	"os"

	"c1device"
)

type epdSessionClient interface {
	DrawStaticGray32(c1device.Gray32Frame, c1device.GrayOptions) error
	DrawFastBW(c1device.Frame, bool) error
	Close() error
}

type musicDisplay struct {
	platform    c1device.Platform
	grayPlat    c1device.Gray32Platform
	session     epdSessionClient
	supported   bool
	everDrawn   bool
	lastModeBW  bool
	hasLastGray bool
	lastGray    c1device.Gray32Frame
	hasLastBW   bool
	lastBW      c1device.Frame
}

func newMusicDisplay(platform c1device.Platform, session epdSessionClient) *musicDisplay {
	d := &musicDisplay{
		platform: platform,
		session:  session,
	}
	if session != nil {
		d.supported = true
	}
	if gp, ok := platform.(c1device.Gray32Platform); ok {
		d.grayPlat = gp
		if !d.supported && gp.SupportsGray32() {
			d.supported = true
		}
	}
	return d
}

func (d *musicDisplay) SupportsGray32() bool {
	return d.supported
}

func (d *musicDisplay) Close() error {
	if d.session == nil {
		return nil
	}
	err := d.session.Close()
	d.session = nil
	return err
}

func (d *musicDisplay) dropSession(reason error) {
	if reason != nil {
		fmt.Fprintf(os.Stderr, "music-player epd fallback: %v\n", reason)
	}
	if d.session != nil {
		_ = d.session.Close()
		d.session = nil
	}
	d.hasLastGray = false
	d.hasLastBW = false
}

func (d *musicDisplay) DrawGray32(next c1device.Gray32Frame, initial bool) error {
	if d.hasLastGray && !d.lastModeBW && !initial && next == d.lastGray {
		return nil
	}
	opts := c1device.GrayOptions{Clear: c1device.GrayClearNative}
	if !initial && d.everDrawn && !d.lastModeBW && d.hasLastGray {
		dirty, changed := diffGray32Bounds(d.lastGray, next)
		if !changed {
			return nil
		}
		opts.Clear = c1device.GrayClearFastWhite
		fullBounds := image.Rect(0, 0, c1device.DisplayWidth, c1device.DisplayHeight)
		if dirty != fullBounds {
			opts.Region = &dirty
		}
	}

	if d.session != nil {
		if err := d.session.DrawStaticGray32(next, opts); err == nil {
			d.lastGray = next
			d.hasLastGray = true
			d.hasLastBW = false
			d.lastModeBW = false
			d.everDrawn = true
			return nil
		} else {
			d.dropSession(err)
		}
	}
	if d.grayPlat != nil && d.grayPlat.SupportsGray32() {
		if err := d.grayPlat.DrawGray32(next, opts); err == nil {
			d.lastGray = next
			d.hasLastGray = true
			d.hasLastBW = false
			d.lastModeBW = false
			d.everDrawn = true
			return nil
		} else {
			fmt.Fprintf(os.Stderr, "music-player gray32 fallback: %v\n", err)
		}
	}
	// Hardware 32-gray failed or unavailable: caller should fall back to 1-bit BW.
	return errGray32Unavailable
}

var errGray32Unavailable = fmt.Errorf("gray32 unavailable")

func (d *musicDisplay) DrawBW(next c1device.Frame, full bool) error {
	if d.hasLastBW && d.lastModeBW && !full && next == d.lastBW {
		return nil
	}
	if d.session != nil {
		forceWhite := !d.everDrawn || !d.lastModeBW || full
		if err := d.session.DrawFastBW(next, forceWhite); err == nil {
			d.lastBW = next
			d.hasLastBW = true
			d.hasLastGray = false
			d.lastModeBW = true
			d.everDrawn = true
			return nil
		} else {
			d.dropSession(err)
			full = true
		}
	}
	if !d.everDrawn || !d.lastModeBW {
		full = true
	}
	if err := d.platform.Draw(next, full); err != nil {
		return err
	}
	d.lastBW = next
	d.hasLastBW = true
	d.hasLastGray = false
	d.lastModeBW = true
	d.everDrawn = true
	return nil
}

// diffGray32Bounds returns the tight pixel bounding box of differences between
// prev and next, expanded by 1px for clean e-ink edge clearing.
func diffGray32Bounds(prev, next c1device.Gray32Frame) (image.Rectangle, bool) {
	minX, minY := c1device.DisplayWidth, c1device.DisplayHeight
	maxX, maxY := -1, -1
	for y := 0; y < c1device.DisplayHeight; y++ {
		row := y * c1device.DisplayWidth
		for x := 0; x < c1device.DisplayWidth; x++ {
			if prev[row+x] != next[row+x] {
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if maxX < 0 {
		return image.Rectangle{}, false
	}
	rect := image.Rect(minX-1, minY-1, maxX+2, maxY+2).Intersect(image.Rect(0, 0, c1device.DisplayWidth, c1device.DisplayHeight))
	return rect, !rect.Empty()
}
