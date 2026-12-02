package main

import (
	"fmt"
	"strings"
)

const (
	displayWidth  = 296
	displayHeight = 152
)

type frame [displayWidth * (displayHeight / 8)]byte

type audioState struct {
	version         string
	physical        string
	gadget          string
	seconds         int
	usbConnected    bool
	speakerOn       bool
	microphoneOn    bool
	speakerMuted    bool
	microphoneMuted bool
	speakerVolume   int
	errorMessage    string
}

func renderAudio(state audioState) frame {
	var output frame

	// A compact, high-contrast layout matches the device's monochrome display:
	// an inverted title bar, two control cards, and a keyboard hint row.
	fillRect(&output, 0, 0, displayWidth, 24)
	drawTextInverted(&output, 10, 5, "USB AUDIO", 2)
	drawTextInverted(&output, 224, 8, "C1-SLIM", 1)

	connection := "WAITING FOR PC"
	if state.usbConnected {
		connection = "PC CONNECTED"
	}
	drawText(&output, 10, 30, connection, 1)
	drawText(&output, 207, 30, "48K STEREO", 1)
	line(&output, 10, 41, 286, 41)

	drawAudioCard(&output, 10, 48, 134, 66, "SPEAKER", state.speakerOn, state.speakerMuted)
	drawAudioCard(&output, 152, 48, 134, 66, "MICROPHONE", state.microphoneOn, state.microphoneMuted)

	line(&output, 10, 122, 286, 122)
	if state.errorMessage != "" {
		drawText(&output, 10, 126, truncateText(state.errorMessage, 28), 1)
	} else {
		drawText(&output, 10, 126, "Q SPK  W MIC", 1)
	}
	volume := fmtVolume(state.speakerVolume)
	drawText(&output, 286-len(volume)*6, 126, volume, 1)
	drawText(&output, 10, 140, "VOL +/- BACK", 1)
	version := strings.ToUpper("V" + state.version)
	drawText(&output, 286-len(version)*6, 140, version, 1)
	return output
}

func fmtVolume(value int) string {
	return fmt.Sprintf("VOL %d", value)
}

func drawAudioCard(output *frame, x, y, width, height int, title string, enabled, muted bool) {
	strokeRect(output, x, y, width, height)
	fillRect(output, x+1, y+1, width-2, 17)
	drawTextInverted(output, x+7, y+6, title, 1)
	status := "OFF"
	if enabled {
		if muted {
			status = "MUTE"
		} else {
			status = "ON"
		}
	}
	drawText(output, x+9, y+28, status, 2)
	if title == "SPEAKER" {
		drawText(output, x+76, y+31, "PC", 1)
		drawText(output, x+76, y+41, "PLAY", 1)
	} else {
		drawText(output, x+78, y+31, "PC", 1)
		drawText(output, x+68, y+41, "RECORD", 1)
	}
}

func truncateText(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max])
}

func strokeRect(output *frame, x, y, width, height int) {
	for offset := 0; offset < width; offset++ {
		setPixel(output, x+offset, y)
		setPixel(output, x+offset, y+height-1)
	}
	for offset := 0; offset < height; offset++ {
		setPixel(output, x, y+offset)
		setPixel(output, x+width-1, y+offset)
	}
}

func fillRect(output *frame, x, y, width, height int) {
	for row := 0; row < height; row++ {
		for column := 0; column < width; column++ {
			setPixel(output, x+column, y+row)
		}
	}
}

func line(output *frame, x1, y1, x2, y2 int) {
	if x1 == x2 {
		for y := y1; y <= y2; y++ {
			setPixel(output, x1, y)
		}
		return
	}
	if x1 > x2 {
		x1, x2 = x2, x1
	}
	for x := x1; x <= x2; x++ {
		setPixel(output, x, y1)
	}
}

func drawText(output *frame, x, y int, text string, scale int) {
	for _, character := range text {
		drawCharacter(output, x, y, character, scale, false)
		x += 6 * scale
	}
}

func drawTextInverted(output *frame, x, y int, text string, scale int) {
	fillRect(output, x, y, len([]rune(text))*6*scale-1, 7*scale)
	for _, character := range text {
		drawCharacter(output, x, y, character, scale, true)
		x += 6 * scale
	}
}

func drawCharacter(output *frame, x, y int, character rune, scale int, erase bool) {
	glyph, ok := glyphs[character]
	if !ok {
		glyph = glyphs['?']
	}
	for row, bits := range glyph {
		for column := 0; column < 5; column++ {
			if bits&(1<<column) == 0 {
				continue
			}
			for dy := 0; dy < scale; dy++ {
				for dx := 0; dx < scale; dx++ {
					if erase {
						clearPixel(output, x+column*scale+dx, y+row*scale+dy)
					} else {
						setPixel(output, x+column*scale+dx, y+row*scale+dy)
					}
				}
			}
		}
	}
}

func setPixel(output *frame, x, y int) {
	if x < 0 || x >= displayWidth || y < 0 || y >= displayHeight {
		return
	}
	output[(y/8)*displayWidth+x] |= 0x80 >> (y & 7)
}

func clearPixel(output *frame, x, y int) {
	if x < 0 || x >= displayWidth || y < 0 || y >= displayHeight {
		return
	}
	output[(y/8)*displayWidth+x] &^= 0x80 >> (y & 7)
}

var glyphs = map[rune][7]byte{
	' ': {}, '-': {0, 0, 0, 31}, '+': {4, 4, 31, 4, 4}, ':': {0, 12, 12, 0, 12, 12},
	'.': {0, 0, 0, 0, 0, 12, 12}, '/': {16, 16, 8, 8, 4, 4, 2},
	'?': {14, 17, 16, 12, 4, 0, 4},
	'0': {14, 17, 25, 21, 19, 17, 14}, '1': {4, 6, 4, 4, 4, 4, 14},
	'2': {14, 17, 16, 14, 1, 1, 31}, '3': {31, 16, 8, 12, 16, 17, 14},
	'4': {8, 12, 10, 9, 31, 8, 8}, '5': {31, 1, 15, 16, 16, 17, 14},
	'6': {28, 2, 1, 15, 17, 17, 14}, '7': {31, 16, 16, 8, 4, 2, 1},
	'8': {14, 17, 17, 14, 17, 17, 14}, '9': {14, 17, 17, 30, 16, 8, 7},
	'A': {4, 10, 17, 17, 31, 17, 17}, 'B': {15, 17, 17, 15, 17, 17, 15},
	'C': {14, 17, 1, 1, 1, 17, 14}, 'D': {15, 17, 17, 17, 17, 17, 15},
	'E': {31, 1, 1, 15, 1, 1, 31}, 'F': {31, 1, 1, 15, 1, 1, 1},
	'G': {30, 17, 1, 1, 25, 17, 30}, 'H': {17, 17, 17, 31, 17, 17, 17},
	'I': {14, 4, 4, 4, 4, 4, 14}, 'J': {28, 8, 8, 8, 8, 9, 6},
	'K': {17, 9, 5, 3, 5, 9, 17}, 'L': {1, 1, 1, 1, 1, 1, 31},
	'M': {17, 27, 21, 21, 21, 17, 17}, 'N': {17, 19, 21, 25, 17, 17, 17},
	'O': {14, 17, 17, 17, 17, 17, 14}, 'P': {15, 17, 17, 15, 1, 1, 1},
	'Q': {14, 17, 17, 17, 21, 9, 22}, 'R': {15, 17, 17, 15, 5, 9, 17},
	'S': {14, 17, 1, 14, 16, 17, 14}, 'T': {31, 21, 4, 4, 4, 4, 4},
	'U': {17, 17, 17, 17, 17, 17, 14}, 'V': {17, 17, 10, 4, 4, 4, 4},
	'W': {17, 17, 21, 21, 21, 21, 10}, 'X': {17, 10, 4, 4, 10, 17, 17},
	'Y': {17, 10, 4, 4, 4, 4, 4}, 'Z': {31, 16, 8, 4, 2, 1, 31},
}
