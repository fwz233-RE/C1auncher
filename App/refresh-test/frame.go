package main

import (
	"fmt"
	"math"
	"time"
)

const width, height = 296, 152
const frameBytes = width * height / 8

type frame [frameBytes]byte

// Original 5x7 glyphs shared with this repository's Bad Apple player.
var glyphs = map[rune][7]byte{
	'A': {14, 17, 17, 31, 17, 17, 17}, 'B': {30, 17, 17, 30, 17, 17, 30},
	'C': {14, 17, 16, 16, 16, 17, 14}, 'D': {30, 17, 17, 17, 17, 17, 30},
	'E': {31, 16, 16, 30, 16, 16, 31}, 'F': {31, 16, 16, 30, 16, 16, 16},
	'G': {14, 17, 16, 23, 17, 17, 15}, 'H': {17, 17, 17, 31, 17, 17, 17},
	'I': {14, 4, 4, 4, 4, 4, 14}, 'J': {7, 2, 2, 2, 18, 18, 12},
	'K': {17, 18, 20, 24, 20, 18, 17}, 'L': {16, 16, 16, 16, 16, 16, 31},
	'M': {17, 27, 21, 21, 17, 17, 17}, 'N': {17, 25, 21, 19, 17, 17, 17},
	'O': {14, 17, 17, 17, 17, 17, 14}, 'P': {30, 17, 17, 30, 16, 16, 16},
	'Q': {14, 17, 17, 17, 21, 18, 13}, 'R': {30, 17, 17, 30, 20, 18, 17},
	'S': {15, 16, 16, 14, 1, 1, 30}, 'T': {31, 4, 4, 4, 4, 4, 4},
	'U': {17, 17, 17, 17, 17, 17, 14}, 'V': {17, 17, 17, 17, 17, 10, 4},
	'W': {17, 17, 17, 21, 21, 21, 10}, 'X': {17, 17, 10, 4, 10, 17, 17},
	'Y': {17, 17, 10, 4, 4, 4, 4}, 'Z': {31, 1, 2, 4, 8, 16, 31},
	'0': {14, 17, 19, 21, 25, 17, 14}, '1': {4, 12, 4, 4, 4, 4, 14},
	'2': {14, 17, 1, 2, 4, 8, 31}, '3': {30, 1, 1, 14, 1, 1, 30},
	'4': {2, 6, 10, 18, 31, 2, 2}, '5': {31, 16, 16, 30, 1, 1, 30},
	'6': {14, 16, 16, 30, 17, 17, 14}, '7': {31, 1, 2, 4, 8, 8, 8},
	'8': {14, 17, 17, 14, 17, 17, 14}, '9': {14, 17, 17, 15, 1, 1, 14},
	'/': {1, 1, 2, 4, 8, 16, 16}, ':': {0, 4, 4, 0, 4, 4, 0},
	'.': {0, 0, 0, 0, 0, 4, 4}, '-': {0, 0, 0, 31, 0, 0, 0},
	'+': {0, 4, 4, 31, 4, 4, 0}, '_': {0, 0, 0, 0, 0, 0, 31},
	'(': {2, 4, 8, 8, 8, 4, 2}, ')': {8, 4, 2, 2, 2, 4, 8},
}

func pixel(f *frame, x, y int, black bool) {
	if x < 0 || x >= width || y < 0 || y >= height {
		return
	}
	off, mask := (y/8)*width+x, byte(0x80>>uint(y%8))
	if black {
		f[off] |= mask
	} else {
		f[off] &^= mask
	}
}
func rect(f *frame, x, y, w, h int, black bool) {
	for yy := y; yy < y+h; yy++ {
		for xx := x; xx < x+w; xx++ {
			pixel(f, xx, yy, black)
		}
	}
}
func text(f *frame, x, y int, s string, scale int) {
	for _, r := range s {
		for row, b := range glyphs[r] {
			for col := 0; col < 5; col++ {
				if b&(1<<uint(4-col)) != 0 {
					rect(f, x+col*scale, y+row*scale, scale, scale, true)
				}
			}
		}
		x += 6 * scale
	}
}
func circle(f *frame, cx, cy, radius int) {
	for y := -radius; y <= radius; y++ {
		for x := -radius; x <= radius; x++ {
			if x*x+y*y <= radius*radius {
				pixel(f, cx+x, cy+y, true)
			}
		}
	}
}

func clampRank(rank int) byte {
	if rank <= 0 {
		return 0
	}
	if rank >= 31 {
		return 31
	}
	return byte(rank)
}

func grayPixel(g *gray32Frame, x, y int, rank byte) {
	if x < 0 || x >= width || y < 0 || y >= height {
		return
	}
	if rank > 31 {
		rank = 31
	}
	g[y*width+x] = rank
}

func grayRect(g *gray32Frame, x, y, w, h int, rank byte) {
	if rank > 31 {
		rank = 31
	}
	for yy := y; yy < y+h; yy++ {
		if yy < 0 || yy >= height {
			continue
		}
		rowOff := yy * width
		for xx := x; xx < x+w; xx++ {
			if xx < 0 || xx >= width {
				continue
			}
			g[rowOff+xx] = rank
		}
	}
}

func grayText(g *gray32Frame, x, y int, s string, scale int, rank byte) {
	for _, r := range s {
		for row, b := range glyphs[r] {
			for col := 0; col < 5; col++ {
				if b&(1<<uint(4-col)) != 0 {
					grayRect(g, x+col*scale, y+row*scale, scale, scale, rank)
				}
			}
		}
		x += 6 * scale
	}
}

func grayShadedCircle(g *gray32Frame, cx, cy, radius int) {
	r2 := float64(radius * radius)
	for y := -radius; y <= radius; y++ {
		for x := -radius; x <= radius; x++ {
			d2 := float64(x*x + y*y)
			if d2 <= r2 {
				norm := math.Sqrt(d2 / r2)
				rank := clampRank(int(math.Round(31.0 - norm*25.0)))
				px, py := cx+x, cy+y
				if px >= 0 && px < width && py >= 0 && py < height {
					idx := py*width + px
					if rank > g[idx] {
						g[idx] = rank
					}
				}
			}
		}
	}
}

var modes = [...]string{"MOVE", "FLIP", "SCENE"}

func headerLine(s state) string {
	line := "REFRESH TEST / " + s.backend.String() + " / " + modes[s.mode]
	if s.backend == backendGray32 {
		line += " / " + s.grayClearMode().String()
	}
	return line
}

func statusLine(s state, status string) string {
	line := fmt.Sprintf("WAIT %4d MS / S%04d / %s", s.interval.Milliseconds(), s.segment, status)
	if s.notice != "" {
		line += " / " + s.notice
	}
	return line
}

func footerLine1(s state) string {
	switch s.backend {
	case backendGray32:
		return "B:MODE G:CLEAR M:PAT Q-Y:SPD H:HELP"
	case backendDyn32:
		return "B:MODE M:PAT Y:100 U:50 I:33 H:HELP"
	case backendFastBW:
		return "B:MODE M:PAT Q-I:SPD (33MS) H:HELP"
	default:
		return "W:700 E:500 R:300 B:MODE M:PAT H:HELP"
	}
}

func render(s state, id uint32, elapsed time.Duration, status, logLabel string) frame {
	var f frame
	text(&f, 4, 2, headerLine(s), 1)
	text(&f, 4, 13, statusLine(s, status), 1)
	text(&f, 4, 26, fmt.Sprintf("F%08d", id), 2)
	text(&f, 158, 30, fmt.Sprintf("T%06d MS", elapsed.Milliseconds()%1000000), 1)
	// 24-bit ID, most-significant bit on the left. Each pair of cells is
	// complementary: top black=1, bottom black=0. This exposes mixed frames.
	for bit := 0; bit < 24; bit++ {
		one := id&(1<<uint(23-bit)) != 0
		rect(&f, 4+bit*12, 46, 10, 8, one)
		rect(&f, 4+bit*12, 56, 10, 8, !one)
	}
	// Fixed black/white reference patches for exposure and ghosting checks.
	rect(&f, 4, 68, 12, 60, true)
	rect(&f, 280, 68, 12, 60, false)
	t := elapsed.Seconds()
	switch s.mode {
	case 0:
		phase := math.Mod(t, 4) / 2
		if phase > 1 {
			phase = 2 - phase
		}
		x := 22 + int(phase*226)
		rect(&f, x, 78, 24, 40, true)
		rect(&f, 22, 125, 250, 1, true)
	case 1:
		rect(&f, 22, 68, 250, 60, id%2 == 1)
	case 2:
		// Original procedural scene, sampled from real elapsed time. No media
		// files or low-FPS source sequence can constrain this test.
		for i := 0; i < 5; i++ {
			x := 32 + int(math.Mod(t*42+float64(i*51), 228))
			y := 94 + int(17*math.Sin(t*2+float64(i)))
			circle(&f, x, y, 7+i%3)
		}
		rect(&f, 22, 126, 250, 2, true)
	}
	text(&f, 4, 133, footerLine1(s), 1)
	text(&f, 4, 144, "P:PAUSE C:CLEAN X:EXIT  "+logLabel, 1)
	return f
}

func renderGray32(s state, id uint32, elapsed time.Duration, status, logLabel string) gray32Frame {
	var g gray32Frame
	grayText(&g, 4, 2, headerLine(s), 1, 31)
	grayText(&g, 4, 13, statusLine(s, status), 1, 31)
	grayText(&g, 4, 26, fmt.Sprintf("F%08d", id), 2, 31)
	grayText(&g, 158, 30, fmt.Sprintf("T%06d MS", elapsed.Milliseconds()%1000000), 1, 31)
	if s.backend == backendDyn32 && s.interval <= 33*time.Millisecond {
		grayText(&g, 256, 30, "30FPS", 1, 31)
	}
	// 24-bit complementary ID barcode in pure black (31) / pure white (0).
	for bit := 0; bit < 24; bit++ {
		one := id&(1<<uint(23-bit)) != 0
		topRank, botRank := byte(0), byte(31)
		if one {
			topRank, botRank = 31, 0
		}
		grayRect(&g, 4+bit*12, 46, 10, 8, topRank)
		grayRect(&g, 4+bit*12, 56, 10, 8, botRank)
	}
	// Fixed black (31) and white (0) reference patches.
	grayRect(&g, 4, 68, 12, 60, 31)
	grayRect(&g, 280, 68, 12, 60, 0)

	t := elapsed.Seconds()
	switch s.mode {
	case 0:
		// 32-level linearity calibration ramp (0..31, 8px each across x=20..275).
		for r := 0; r < 32; r++ {
			grayRect(&g, 20+r*8, 68, 8, 16, byte(r))
		}
		for _, mark := range []int{0, 8, 16, 24, 31} {
			grayRect(&g, 20+mark*8, 84, 2, 2, 31)
		}
		// Smooth 32-gray gradient moving block for ghosting and motion checks.
		phase := math.Mod(t, 4) / 2
		if phase > 1 {
			phase = 2 - phase
		}
		x0 := 22 + int(phase*202)
		const blockW = 48
		for dx := 0; dx < blockW; dx++ {
			// Triangle gradient: 4 at edges, 31 across the center band.
			dist := math.Abs(float64(dx) - float64(blockW-1)/2.0)
			norm := dist / (float64(blockW-1) / 2.0)
			rank := clampRank(int(math.Round(31.0 - norm*27.0)))
			grayRect(&g, x0+dx, 87, 1, 36, rank)
		}
		grayRect(&g, 22, 126, 250, 1, 20)
	case 1:
		// Reversing 32-level ramp: every gray level alternates with its complement (r <-> 31-r).
		odd := id%2 == 1
		for r := 0; r < 32; r++ {
			rank := byte(r)
			if odd {
				rank = byte(31 - r)
			}
			grayRect(&g, 20+r*8, 68, 8, 16, rank)
		}
		// 4 alternating multi-level gray blocks to stress gray-to-gray transitions.
		levels := [4]byte{31, 21, 10, 0}
		if odd {
			levels = [4]byte{0, 10, 21, 31}
		}
		for i, rank := range levels {
			grayRect(&g, 22+i*62, 86, 60, 40, rank)
		}
	case 2:
		// Static 32-level calibration strip at the top of the scene area.
		for r := 0; r < 32; r++ {
			grayRect(&g, 20+r*8, 68, 8, 14, byte(r))
		}
		// Smooth travelling sine wave background (ranks 0..14).
		for x := 22; x < 272; x++ {
			wave := 0.5 + 0.5*math.Sin(float64(x)*0.06-t*3.5)
			bandH := 8 + int(wave*26)
			rank := clampRank(int(math.Round(4.0 + wave*12.0)))
			grayRect(&g, x, 126-bandH, 1, bandH, rank)
		}
		// Five radially-shaded 32-gray spheres gliding smoothly across the field.
		for i := 0; i < 5; i++ {
			cx := 34 + int(math.Mod(t*56+float64(i*48), 224))
			cy := 102 + int(13*math.Sin(t*2.4+float64(i)*1.2))
			grayShadedCircle(&g, cx, cy, 8+i%3)
		}
		grayRect(&g, 22, 126, 250, 1, 24)
	}
	grayText(&g, 4, 133, footerLine1(s), 1, 31)
	grayText(&g, 4, 144, "P:PAUSE C:CLEAN X:EXIT  "+logLabel, 1, 31)
	return g
}

func helpFrame() frame {
	var f frame
	text(&f, 4, 2, "REFRESH TEST", 2)
	lines := []string{
		"B: KERNEL / FAST_BW / GRAY32 / DYN32",
		"G: GRAY32 CLEAR (FAST / NATIVE)",
		"Q:1000 W:700 E:500 R:300 T:200 Y:100 MS",
		"U:50 I:33 MS (FAST_BW / DYN32 ONLY)",
		"RIGHT/+ FASTER  LEFT/- SLOWER",
		"M / TAB: MOVE / FLIP / SCENE",
		"SPACE / OK / P: PAUSE / RESUME",
		"C: NEW SEGMENT / CLEAN  H: CLOSE HELP",
		"X / BACK / HOME / ESC: EXIT",
		"WAIT IS SOFTWARE DELAY / NOT PANEL FPS",
		"FILM 20-30S PER SETTING / KEEP CSV",
		"FAST FLASHES: STOP IF UNCOMFORTABLE",
	}
	for i, line := range lines {
		text(&f, 4, 20+i*11, line, 1)
	}
	return f
}
