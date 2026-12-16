package services

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
)

// trayIconSize is large enough for the small icon of any scale of the screen.
const trayIconSize = 64

// trayDots are the marks on the icon; the normal state has none.
var trayDots = map[TrayState]color.NRGBA{ //nolint:gochecknoglobals // a constant table
	TraySyncing:  {R: 0x1d, G: 0x8c, B: 0xf8, A: 0xff},
	TrayError:    {R: 0xe5, G: 0x3e, B: 0x3e, A: 0xff},
	TrayIncoming: {R: 0xf5, G: 0x9e, B: 0x0b, A: 0xff},
}

// TrayIcons returns the icon of every state as PNG, made from the icon of the
// application.
func TrayIcons(appIcon []byte) (map[TrayState][]byte, error) {
	src, err := png.Decode(bytes.NewReader(appIcon))
	if err != nil {
		return nil, fmt.Errorf("decode the icon: %w", err)
	}
	icons := map[TrayState][]byte{}
	for _, state := range []TrayState{TrayNormal, TrayIncoming, TrayError, TraySyncing} {
		img := shrink(src, trayIconSize)
		if dot, ok := trayDots[state]; ok {
			drawDot(img, dot)
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			return nil, fmt.Errorf("encode the icon: %w", err)
		}
		icons[state] = buf.Bytes()
	}
	return icons, nil
}

// shrink averages the pixels of src into a square of the size.
func shrink(src image.Image, size int) *image.NRGBA {
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		y0, y1 := b.Min.Y+y*b.Dy()/size, b.Min.Y+max((y+1)*b.Dy()/size, y*b.Dy()/size+1)
		for x := range size {
			x0, x1 := b.Min.X+x*b.Dx()/size, b.Min.X+max((x+1)*b.Dx()/size, x*b.Dx()/size+1)
			var r, g, bl, a, n uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					cr, cg, cb, ca := src.At(sx, sy).RGBA() // premultiplied, 16 bits
					r, g, bl, a, n = r+uint64(cr), g+uint64(cg), bl+uint64(cb), a+uint64(ca), n+1
				}
			}
			dst.Set(x, y, color.RGBA64{R: uint16(r / n), G: uint16(g / n), B: uint16(bl / n), A: uint16(a / n)}) //nolint:gosec // G115: an average of 16-bit values
		}
	}
	return dst
}

// drawDot puts a circle with a white rim into the lower right corner.
func drawDot(img *image.NRGBA, c color.NRGBA) {
	size := img.Bounds().Dx()
	radius := size * 9 / 32
	center := size - radius
	white := color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	for y := center - radius; y < size; y++ {
		for x := center - radius; x < size; x++ {
			d := (x-center)*(x-center) + (y-center)*(y-center)
			switch {
			case d <= (radius-3)*(radius-3):
				img.SetNRGBA(x, y, c)
			case d <= radius*radius:
				img.SetNRGBA(x, y, white)
			}
		}
	}
}
