package main

import (
	"errors"
	"image"
	"image/color"
	"image/gif"
	"os"
	"time"

	"c1device"
)

func gray32Palette() color.Palette {
	palette := make(color.Palette, 32)
	for rank := 0; rank < 32; rank++ {
		lum := uint8(255 - (rank*255+15)/31)
		palette[rank] = color.Gray{Y: lum}
	}
	return palette
}

func writePreview(path string, interval time.Duration) error {
	const scale = 3
	g := gif.GIF{LoopCount: 0}
	palette := gray32Palette()
	delay := int(interval / (10 * time.Millisecond))
	if delay < 1 {
		delay = 1
	}
	scratch := image.NewGray(image.Rect(0, 0, c1device.DisplayWidth, c1device.DisplayHeight))
	for step := 0; step < frameCount; step++ {
		renderInto(scratch, step)
		dst := image.NewPaletted(image.Rect(0, 0, c1device.DisplayWidth*scale, c1device.DisplayHeight*scale), palette)
		for y := 0; y < c1device.DisplayHeight; y++ {
			srcOff := y * scratch.Stride
			for x := 0; x < c1device.DisplayWidth; x++ {
				rank := grayToRank(scratch.Pix[srcOff+x])
				for sy := 0; sy < scale; sy++ {
					dstRow := (y*scale+sy)*dst.Stride + x*scale
					for sx := 0; sx < scale; sx++ {
						dst.Pix[dstRow+sx] = rank
					}
				}
			}
		}
		g.Image = append(g.Image, dst)
		g.Delay = append(g.Delay, delay)
		g.Disposal = append(g.Disposal, gif.DisposalNone)
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	return errors.Join(gif.EncodeAll(file, &g), file.Close())
}
