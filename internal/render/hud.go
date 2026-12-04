package render

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"sync"

	"github.com/ronan-s1/cursor-minitoo/internal/protocol"
)

var hudMascots sync.Map // model family -> immutable PNG

// HUDMascotPNG returns transparent pixel art for the macOS meeting popup.
func HUDMascotPNG(model string) []byte {
	family := protocol.ModelFamily(model)
	if family == "" {
		family = "cursor"
	}
	if cached, ok := hudMascots.Load(family); ok {
		return cached.([]byte)
	}

	frame := make([]byte, FrameSize)
	drawModelMascot(frame, protocol.DisplaySnapshot{Model: family}, protocol.ModeDone, palettes[protocol.ModeDone], 0, 1)

	img := image.NewNRGBA(image.Rect(0, 0, Width, Height))
	var bounds image.Rectangle
	for y := 0; y < Height; y++ {
		for x := 0; x < Width; x++ {
			off := (y*Width + x) * Channels
			r, g, b := frame[off], frame[off+1], frame[off+2]
			if r != 0 || g != 0 || b != 0 {
				img.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: 255})
				bounds = bounds.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}

	var out bytes.Buffer
	if err := png.Encode(&out, img.SubImage(bounds)); err != nil {
		return nil
	}
	cached, _ := hudMascots.LoadOrStore(family, out.Bytes())
	return cached.([]byte)
}
