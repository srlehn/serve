// Package modulestream is the form in which barcodes go to a page that
// draws them itself: the modules of each code and their colors, and no
// picture, so that neither side spends time on pixels or on compressing
// them, and the page scales the code to its screen.
//
// A code is one byte with the number of its colors less one, three bytes
// for each color, red, green and blue, and then one byte for each module,
// row by row, the index of its color. The quiet zone is part of the
// modules. The width and the height are not in it, because all codes of a
// stream share them.
package modulestream

import (
	"fmt"
	"image"
)

// Append appends code, drawn with one pixel for each module, to dst.
func Append(dst []byte, code *image.Paletted) ([]byte, error) {
	if n := len(code.Palette); n < 1 || n > 256 {
		return nil, fmt.Errorf(`modulestream: a code has 1 to 256 colors, not %d`, n)
	}
	dst = append(dst, byte(len(code.Palette)-1))
	for _, c := range code.Palette {
		r, g, b, _ := c.RGBA()
		dst = append(dst, byte(r>>8), byte(g>>8), byte(b>>8))
	}
	for y := code.Rect.Min.Y; y < code.Rect.Max.Y; y++ {
		row := code.PixOffset(code.Rect.Min.X, y)
		dst = append(dst, code.Pix[row:row+code.Rect.Dx()]...)
	}
	return dst, nil
}
