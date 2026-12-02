package main

import (
	"encoding/binary"
	"sort"
	"sync"

	"c1device"
	_ "embed"
)

// Same 30064 glyphs as C1ancher's package manager, native 16px, SIL OFL 1.1.
//go:embed assets/pkg-font.bin
var ankiBitmap []byte

var (
	mergedFontOnce sync.Once
	mergedFontData []byte
)

func getAnkiBitmapData() []byte {
	mergedFontOnce.Do(func() {
		mergedFontData = mergeBitmapGlyphs(ankiBitmap, ipaGlyphOverlay())
	})
	return mergedFontData
}

func newAnkiFace(body bool) (*c1device.Face, error) {
	height := 16
	if body {
		height = 18
	}
	return c1device.NewBitmapFace(getAnkiBitmapData(), height)
}

type bitmapRecord struct {
	cp    rune
	width uint8
	rows  [16]uint16
}

// mergeBitmapGlyphs inserts extra glyphs (such as IPA phonetic symbols) into
// the sorted C1BF font table without overriding existing glyphs.
func mergeBitmapGlyphs(base []byte, extras []bitmapRecord) []byte {
	if len(base) < 4 || string(base[:4]) != "C1BF" || len(extras) == 0 {
		return base
	}
	body := base[4:]
	n := len(body) / 37
	existing := make(map[rune]struct{}, n)
	for i := 0; i < n; i++ {
		cp := rune(binary.LittleEndian.Uint32(body[i*37:]))
		existing[cp] = struct{}{}
	}
	var toAdd []bitmapRecord
	for _, rec := range extras {
		if _, ok := existing[rec.cp]; !ok {
			toAdd = append(toAdd, rec)
			existing[rec.cp] = struct{}{}
		}
	}
	if len(toAdd) == 0 {
		return base
	}
	sort.Slice(toAdd, func(i, j int) bool { return toAdd[i].cp < toAdd[j].cp })

	out := make([]byte, 0, len(base)+len(toAdd)*37)
	out = append(out, 'C', '1', 'B', 'F')
	bi, ei := 0, 0
	var recBuf [37]byte
	for bi < n || ei < len(toAdd) {
		takeExtra := false
		if bi >= n {
			takeExtra = true
		} else if ei < len(toAdd) {
			bcp := rune(binary.LittleEndian.Uint32(body[bi*37:]))
			if toAdd[ei].cp < bcp {
				takeExtra = true
			}
		}
		if takeExtra {
			r := toAdd[ei]
			binary.LittleEndian.PutUint32(recBuf[0:4], uint32(r.cp))
			recBuf[4] = r.width
			for row := 0; row < 16; row++ {
				binary.BigEndian.PutUint16(recBuf[5+row*2:], r.rows[row])
			}
			out = append(out, recBuf[:]...)
			ei++
		} else {
			out = append(out, body[bi*37:(bi+1)*37]...)
			bi++
		}
	}
	return out
}
