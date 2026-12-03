package main

import (
	"image"
	"image/color"
	"math"

	"c1device"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

const frameCount = 36

// Palette designed for 32-level grayscale e-paper (0=white..31=black) while
// remaining crisp under 1-bit thresholding (< 128 -> black, >= 128 -> white):
// soft shadows, clouds, pouch/body shading and highlights stay >= 140 so the
// legacy 1-bit fallback stays clean, while structural strokes and spokes stay <= 104.
var (
	paper           = color.Gray{Y: 255} // rank 0
	cloudLight      = color.Gray{Y: 238} // rank 2
	cloudShade      = color.Gray{Y: 222} // rank 4
	bodyShade       = color.Gray{Y: 214} // rank 5
	shadowLight     = color.Gray{Y: 214} // rank 5
	pouchFill       = color.Gray{Y: 204} // rank 6
	billHighlight   = color.Gray{Y: 196} // rank 7
	hubHighlight    = color.Gray{Y: 192} // rank 8
	bodyContour     = color.Gray{Y: 186} // rank 8
	shadowMid       = color.Gray{Y: 184} // rank 9
	roadPebble      = color.Gray{Y: 184} // rank 9
	wingLight       = color.Gray{Y: 220} // rank 4
	wingMid         = color.Gray{Y: 176} // rank 10
	pouchShade      = color.Gray{Y: 166} // rank 11
	tireRimShade    = color.Gray{Y: 164} // rank 11
	chainringFill   = color.Gray{Y: 168} // rank 11
	tailFeather     = color.Gray{Y: 152} // rank 13
	wingShadow      = color.Gray{Y: 142} // rank 14
	wheelSpokeLight = color.Gray{Y: 104} // rank 18 (1-bit black)
	farLegShade     = color.Gray{Y: 92}  // rank 20 (1-bit black)
	wheelSpokeDark  = color.Gray{Y: 56}  // rank 24 (1-bit black)
	billBody        = color.Gray{Y: 52}  // rank 25 (1-bit black)
	roadDash        = color.Gray{Y: 52}  // rank 25 (1-bit black)
	tailDark        = color.Gray{Y: 36}  // rank 27 (1-bit black)
	roadLine        = color.Gray{Y: 24}  // rank 28 (1-bit black)
	inkSoft         = color.Gray{Y: 20}  // rank 29 (1-bit black)
	nearLegInk      = color.Gray{Y: 16}  // rank 29 (1-bit black)
	ink             = color.Gray{Y: 0}   // rank 31 (1-bit black)
)

type point struct{ x, y float64 }
type drawing struct{ *image.Gray }

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (d drawing) dot(x, y, radius int, c color.Gray) {
	if radius <= 0 {
		if x >= 0 && x < c1device.DisplayWidth && y >= 0 && y < c1device.DisplayHeight {
			d.SetGray(x, y, c)
		}
		return
	}
	y0 := clampInt(y-radius, 0, c1device.DisplayHeight-1)
	y1 := clampInt(y+radius, 0, c1device.DisplayHeight-1)
	x0 := clampInt(x-radius, 0, c1device.DisplayWidth-1)
	x1 := clampInt(x+radius, 0, c1device.DisplayWidth-1)
	r2 := radius * radius
	for py := y0; py <= y1; py++ {
		dy := py - y
		for px := x0; px <= x1; px++ {
			dx := px - x
			if dx*dx+dy*dy <= r2 {
				d.SetGray(px, py, c)
			}
		}
	}
}

func (d drawing) line(a, b point, radius int, c color.Gray) {
	n := int(math.Ceil(math.Max(math.Abs(b.x-a.x), math.Abs(b.y-a.y))))
	if n < 1 {
		n = 1
	}
	for i := 0; i <= n; i++ {
		t := float64(i) / float64(n)
		d.dot(int(math.Round(a.x+(b.x-a.x)*t)), int(math.Round(a.y+(b.y-a.y)*t)), radius, c)
	}
}

func (d drawing) path(points []point, radius int, c color.Gray) {
	for i := 1; i < len(points); i++ {
		d.line(points[i-1], points[i], radius, c)
	}
}

func (d drawing) ellipse(cx, cy, rx, ry float64, c color.Gray) {
	if rx <= 0 || ry <= 0 {
		return
	}
	y0 := clampInt(int(math.Floor(cy-ry)), 0, c1device.DisplayHeight-1)
	y1 := clampInt(int(math.Ceil(cy+ry)), 0, c1device.DisplayHeight-1)
	x0 := clampInt(int(math.Floor(cx-rx)), 0, c1device.DisplayWidth-1)
	x1 := clampInt(int(math.Ceil(cx+rx)), 0, c1device.DisplayWidth-1)
	invRx := 1.0 / rx
	invRy := 1.0 / ry
	for y := y0; y <= y1; y++ {
		dy := (float64(y) - cy) * invRy
		dy2 := dy * dy
		for x := x0; x <= x1; x++ {
			dx := (float64(x) - cx) * invRx
			if dx*dx+dy2 <= 1 {
				d.SetGray(x, y, c)
			}
		}
	}
}

func (d drawing) polygon(p []point, c color.Gray) {
	if len(p) < 3 {
		return
	}
	minX, maxX := p[0].x, p[0].x
	minY, maxY := p[0].y, p[0].y
	for _, pt := range p[1:] {
		if pt.x < minX {
			minX = pt.x
		}
		if pt.x > maxX {
			maxX = pt.x
		}
		if pt.y < minY {
			minY = pt.y
		}
		if pt.y > maxY {
			maxY = pt.y
		}
	}
	x0 := clampInt(int(math.Floor(minX)), 0, c1device.DisplayWidth-1)
	x1 := clampInt(int(math.Ceil(maxX)), 0, c1device.DisplayWidth-1)
	y0 := clampInt(int(math.Floor(minY)), 0, c1device.DisplayHeight-1)
	y1 := clampInt(int(math.Ceil(maxY)), 0, c1device.DisplayHeight-1)
	for y := y0; y <= y1; y++ {
		py := float64(y) + 0.5
		for x := x0; x <= x1; x++ {
			inside := false
			j := len(p) - 1
			px := float64(x) + 0.5
			for i := range p {
				if (p[i].y > py) != (p[j].y > py) && px < (p[j].x-p[i].x)*(py-p[i].y)/(p[j].y-p[i].y)+p[i].x {
					inside = !inside
				}
				j = i
			}
			if inside {
				d.SetGray(x, y, c)
			}
		}
	}
	d.path(append(append([]point{}, p...), p[0]), 0, c)
}

func (d drawing) curve(a, b, c, e point, radius int, shade color.Gray) {
	prev := a
	for i := 1; i <= 48; i++ {
		t := float64(i) / 48
		u := 1 - t
		p := point{
			u*u*u*a.x + 3*u*u*t*b.x + 3*u*t*t*c.x + t*t*t*e.x,
			u*u*u*a.y + 3*u*u*t*b.y + 3*u*t*t*c.y + t*t*t*e.y,
		}
		d.line(prev, p, radius, shade)
		prev = p
	}
}

func (d drawing) text(x, y int, s string, c color.Gray) {
	f := font.Drawer{Dst: d.Gray, Src: image.NewUniform(c), Face: basicfont.Face7x13, Dot: fixed.P(x, y)}
	f.DrawString(s)
}

func (d drawing) drawCloud(cx, cy float64) {
	// Soft two-tone cloud: lower underside shade with bright puffy crown.
	d.ellipse(cx, cy+2.5, 16, 4.5, cloudShade)
	d.ellipse(cx-8, cy+1.5, 9, 4.5, cloudShade)
	d.ellipse(cx+9, cy+2, 8.5, 4, cloudShade)

	d.ellipse(cx, cy, 15, 4.5, cloudLight)
	d.ellipse(cx-6, cy-2, 8, 5, cloudLight)
	d.ellipse(cx+5, cy-1.5, 9, 4.5, cloudLight)
}

func (d drawing) drawLeg(phase, bob float64, leg int, shade color.Gray) {
	a := phase + float64(leg)*math.Pi
	foot := point{149 + 12*math.Cos(a), 108 + 12*math.Sin(a)}
	knee := point{143 + 6*math.Sin(a), 78 + bob + 4*math.Cos(a)}
	d.path([]point{{126, 62 + bob}, knee, foot}, 1, shade)
	d.line(point{149, 108}, foot, 1, shade)
	d.polygon([]point{{foot.x - 5, foot.y - 2}, {foot.x + 9, foot.y + 2}, {foot.x - 6, foot.y + 3}}, shade)
}

func render(step int) *image.Gray {
	img := image.NewGray(image.Rect(0, 0, c1device.DisplayWidth, c1device.DisplayHeight))
	renderInto(img, step)
	return img
}

func renderInto(img *image.Gray, step int) {
	step = ((step % frameCount) + frameCount) % frameCount
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	d := drawing{img}
	phase := float64(step) * 2 * math.Pi / frameCount
	bob := 1.2 * math.Sin(phase*2)
	tailWag := 0.7 * math.Sin(phase*2-0.6)

	// Distant parallax clouds: repeating 72px sky motif over 360px, moving
	// left 2px/frame (72px per 36-frame cycle -> exact periodicity, half road speed).
	for i := 0; i < 5; i++ {
		cx := float64((i*72-step*2+360)%360) - 24
		d.drawCloud(cx, 27.0)
	}

	// Soft ground projection shadows beneath the bicycle and tires.
	shadowPulse := 1.5 * math.Sin(phase*2)
	d.ellipse(151, 137.5, 88-shadowPulse, 4.2, shadowLight)
	d.ellipse(89, 137.2, 22, 2.8, shadowMid)
	d.ellipse(149, 137.4, 26-shadowPulse*0.5, 2.5, shadowMid)
	d.ellipse(213, 137.2, 22, 2.8, shadowMid)

	// Ground moves left 4px/frame (144px = 3*48px per 36-frame cycle -> exact loop).
	d.line(point{18, 137}, point{278, 137}, 0, roadLine)
	for i := 0; i < 6; i++ {
		x := 20 + float64((i*48-step*4+288)%288)
		d.line(point{x, 142}, point{x + 13, 142}, 0, roadDash)
		px := 20 + float64((i*48+22-step*4+288)%288)
		d.line(point{px, 146}, point{px + 6, 146}, 0, roadPebble)
	}

	// Far leg drawn behind the bicycle frame for 3D depth.
	d.drawLeg(phase, bob, 1, farLegShade)

	// Wheels with soft inner rim bevel, alternating shaded spokes and hub glint.
	for _, cx := range []float64{89, 213} {
		d.ellipse(cx, 108, 27.2, 27.2, inkSoft)
		d.ellipse(cx, 108, 24.4, 24.4, tireRimShade)
		d.ellipse(cx, 108, 22.8, 22.8, paper)
		for k := 0; k < 6; k++ {
			a := phase + float64(k)*math.Pi/3
			spokeColor := wheelSpokeDark
			if k%2 == 1 {
				spokeColor = wheelSpokeLight
			}
			d.line(point{cx, 108}, point{cx + 22.5*math.Cos(a), 108 + 22.5*math.Sin(a)}, 0, spokeColor)
		}
		d.ellipse(cx, 108, 3.8, 3.8, inkSoft)
		d.ellipse(cx-0.6, 107.4, 1.3, 1.3, hubHighlight)
	}

	// Bicycle diamond frame, seat, fork, stem, curved handlebars and shaded chainring.
	d.path([]point{{89, 108}, {121, 74}, {149, 108}, {89, 108}}, 1, inkSoft)
	d.path([]point{{121, 74}, {196, 74}, {149, 108}}, 1, inkSoft)
	d.path([]point{{213, 108}, {195, 69}, {191, 57}, {208, 57}, {211, 63}}, 1, inkSoft)
	d.line(point{121, 74}, point{117, 66}, 1, inkSoft)
	d.line(point{107, 66}, point{130, 66}, 2, ink)
	d.ellipse(149, 108, 8.2, 8.2, inkSoft)
	d.ellipse(149, 108, 5.8, 5.8, chainringFill)
	d.ellipse(149, 108, 3.2, 3.2, paper)
	d.ellipse(149, 108, 1.4, 1.4, inkSoft)

	// Near leg drawn in front of frame and crank.
	d.drawLeg(phase, bob, 0, nearLegInk)

	// Tail with layered feather highlights.
	d.polygon([]point{{109, 47 + bob}, {84, 38 + bob + tailWag}, {96, 57 + bob + tailWag*0.6}, {115, 63 + bob}}, tailDark)
	d.line(point{91, 44 + bob + tailWag*0.7}, point{108, 52 + bob}, 0, tailFeather)
	d.line(point{95, 51 + bob + tailWag*0.5}, point{111, 58 + bob}, 0, tailFeather)
	d.path([]point{{109, 47 + bob}, {84, 38 + bob + tailWag}, {96, 57 + bob + tailWag*0.6}, {115, 63 + bob}}, 0, ink)

	// Pelican body with soft 3D belly contour shading.
	d.ellipse(128, 51+bob, 31, 18, ink)
	d.ellipse(128, 50.5+bob, 28.5, 15.5, bodyContour)
	d.ellipse(127, 49.5+bob, 27.5, 14.2, bodyShade)
	d.ellipse(126, 47.5+bob, 25.5, 11.8, paper)

	// Long curved S-neck with soft underside shading.
	d.curve(point{143, 57 + bob}, point{170, 67 + bob}, point{149, 31 + bob}, point{172, 33 + bob}, 7, ink)
	d.curve(point{143, 56 + bob}, point{167, 64 + bob}, point{150, 31 + bob}, point{172, 33 + bob}, 5, bodyShade)
	d.curve(point{143, 54.5 + bob}, point{164, 60.5 + bob}, point{149.5, 29.8 + bob}, point{172, 32.2 + bob}, 4, paper)

	// Head with subtle lower-cheek shading.
	d.ellipse(176, 32+bob, 13, 10, ink)
	d.ellipse(176, 32+bob, 11, 8, bodyShade)
	d.ellipse(175.5, 30.8+bob, 10, 6.8, paper)

	// Hanging lower throat pouch with two-tone soft fold shading.
	d.polygon([]point{{183, 35 + bob}, {236, 36 + bob}, {213, 51 + bob}, {198, 53 + bob}, {186, 46 + bob}}, ink)
	d.polygon([]point{{188, 38 + bob}, {230, 38 + bob}, {211, 48 + bob}, {199, 50 + bob}, {190, 44 + bob}}, pouchShade)
	d.polygon([]point{{188, 37.5 + bob}, {228, 37.8 + bob}, {211, 45.2 + bob}, {199, 46.5 + bob}, {190, 42 + bob}}, pouchFill)
	d.line(point{193, 45 + bob}, point{214, 44.5 + bob}, 0, bodyContour)

	// Long, almost horizontal upper bill with specular ridge highlight.
	d.polygon([]point{{184, 30 + bob}, {245, 35 + bob}, {236, 39 + bob}, {184, 37 + bob}}, billBody)
	d.path([]point{{184, 30 + bob}, {245, 35 + bob}, {236, 39 + bob}, {184, 37 + bob}}, 0, ink)
	d.line(point{188, 32.5 + bob}, point{234, 35 + bob}, 0, billHighlight)

	// Eye with subtle eyelid rim and crisp pupil.
	d.ellipse(179, 29+bob, 2.2, 2.2, ink)

	// Layered wing with shaded coverts, textured feather bands and handlebar reach.
	d.polygon([]point{
		{111, 45 + bob}, {127, 42 + bob}, {145, 49 + bob}, {158, 56 + bob},
		{149, 60 + bob}, {127, 58 + bob}, {112, 51 + bob},
	}, wingLight)
	d.polygon([]point{
		{112, 49 + bob}, {128, 49 + bob}, {146, 54 + bob}, {156, 57 + bob},
		{148, 60 + bob}, {127, 58 + bob}, {113, 52 + bob},
	}, wingMid)
	d.polygon([]point{
		{114, 52 + bob}, {129, 54 + bob}, {148, 57 + bob}, {146, 61 + bob}, {125, 59 + bob},
	}, wingShadow)
	d.curve(point{112, 44 + bob}, point{125, 38 + bob}, point{143, 50 + bob}, point{158, 56 + bob}, 1, inkSoft)
	d.path([]point{{111, 47 + bob}, {129, 57 + bob}, {150, 59 + bob}, {194, 59}}, 1, inkSoft)
	d.path([]point{{114, 51 + bob}, {126, 59 + bob}, {145, 61 + bob}}, 0, inkSoft)
	d.line(point{121, 48 + bob}, point{140, 55 + bob}, 0, wingShadow)
	d.line(point{190, 61}, point{201, 60}, 1, ink)

	// Top status bar drawn last so clouds never overlap the text.
	d.text(10, 14, "PELICAN / BICYCLE", inkSoft)
	d.text(198, 14, "OK ||  BACK <", inkSoft)
}

// grayToRank quantizes an 8-bit grayscale luminance (255=white..0=black)
// into the C1ancher 32-level rank space (0=pure white..31=pure black).
func grayToRank(y uint8) byte {
	return byte(((255 - int(y)) * 31 + 127) / 255)
}

func packGray32(img *image.Gray) c1device.Gray32Frame {
	var f c1device.Gray32Frame
	for y := 0; y < c1device.DisplayHeight; y++ {
		rowOff := y * c1device.DisplayWidth
		srcOff := y * img.Stride
		for x := 0; x < c1device.DisplayWidth; x++ {
			f[rowOff+x] = grayToRank(img.Pix[srcOff+x])
		}
	}
	return f
}

func pack(img *image.Gray) c1device.Frame {
	var f c1device.Frame
	for y := 0; y < c1device.DisplayHeight; y++ {
		for x := 0; x < c1device.DisplayWidth; x++ {
			if img.GrayAt(x, y).Y < 128 {
				f[(y/8)*c1device.DisplayWidth+x] |= 0x80 >> uint(y&7)
			}
		}
	}
	return f
}

func animationGray32Frames() [frameCount]c1device.Gray32Frame {
	var frames [frameCount]c1device.Gray32Frame
	scratch := image.NewGray(image.Rect(0, 0, c1device.DisplayWidth, c1device.DisplayHeight))
	for i := range frames {
		renderInto(scratch, i)
		frames[i] = packGray32(scratch)
	}
	return frames
}

func animationFrames() [frameCount]c1device.Frame {
	var frames [frameCount]c1device.Frame
	scratch := image.NewGray(image.Rect(0, 0, c1device.DisplayWidth, c1device.DisplayHeight))
	for i := range frames {
		renderInto(scratch, i)
		frames[i] = pack(scratch)
	}
	return frames
}
