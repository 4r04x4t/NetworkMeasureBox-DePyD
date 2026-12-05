//go:build !router

// Package qr makes QR codes (brief N-13 4.8) on github.com/skip2/go-qrcode: error correction
// M, a quiet zone of 4 modules, and three renderings of the module bitmap made here: PNG
// (6 pixels per module, black on white, no metadata), SVG (one white rect and one path, no
// script, no reference, no text) and rows of booleans for a page that draws them itself.
package qr

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"strconv"
	"strings"

	qrcode "github.com/skip2/go-qrcode"
)

// Bounds (4.8 †).
const (
	MaxInput = 1024
	MaxPNG   = 64 << 10
	MaxSVG   = 128 << 10
	Scale    = 6
	Quiet    = 4
)

// ErrTooLong is the error of an input over MaxInput.
var ErrTooLong = errors.New("qr: input too long")

// Bitmap is the module matrix with the quiet zone: true is dark.
type Bitmap [][]bool

// Encode makes the symbol of b in byte mode with error correction M.
func Encode(b []byte) (Bitmap, error) {
	if len(b) == 0 || len(b) > MaxInput {
		return nil, ErrTooLong
	}
	q, err := qrcode.New(string(b), qrcode.Medium)
	if err != nil {
		return nil, err
	}
	return Bitmap(q.Bitmap()), nil // go-qrcode's border is 4 modules (quietZoneSize)
}

// Size is the side in modules, quiet zone included.
func (m Bitmap) Size() int { return len(m) }

// PNG is the bitmap at Scale pixels per module, gray 8-bit.
func (m Bitmap) PNG() ([]byte, error) {
	n := len(m) * Scale
	img := image.NewGray(image.Rect(0, 0, n, n))
	for y := range n {
		for x := range n {
			c := color.Gray{Y: 255}
			if m[y/Scale][x/Scale] {
				c.Y = 0
			}
			img.SetGray(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	if buf.Len() > MaxPNG {
		return nil, ErrTooLong
	}
	return buf.Bytes(), nil
}

// SVG is the bitmap as one svg element in module units.
func (m Bitmap) SVG() ([]byte, error) {
	n := strconv.Itoa(len(m))
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ` + n + ` ` + n + `" shape-rendering="crispEdges">`)
	b.WriteString(`<rect width="` + n + `" height="` + n + `" fill="#fff"/><path fill="#000" d="`)
	for y, row := range m {
		for x, dark := range row {
			if dark {
				b.WriteString("M" + strconv.Itoa(x) + " " + strconv.Itoa(y) + "h1v1h-1z")
			}
		}
	}
	b.WriteString(`"/></svg>`)
	if b.Len() > MaxSVG {
		return nil, ErrTooLong
	}
	return []byte(b.String()), nil
}

// Rows is the bitmap as strings of '1' (dark) and '0', one per row.
func (m Bitmap) Rows() []string {
	out := make([]string, len(m))
	for y, row := range m {
		var b strings.Builder
		for _, dark := range row {
			if dark {
				b.WriteByte('1')
			} else {
				b.WriteByte('0')
			}
		}
		out[y] = b.String()
	}
	return out
}
