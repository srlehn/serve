// Package icon draws serve's icon: an S of colored modules, like the
// codes it sends. Every size and format comes from the one pattern here,
// so that there are no image files to keep alike.
package icon

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
)

// pattern has a letter for the color of each module. The canvas is one
// module larger, so that at 16 pixels and its multiples each module and
// the margin are whole pixels.
var pattern = [...]string{
	`.ccggg.`,
	`c.....y`,
	`c......`,
	`.mmrry.`,
	`......y`,
	`g.....c`,
	`.ggccc.`,
}

const canvas = len(pattern) + 1

var background = color.NRGBA{0x11, 0x11, 0x11, 0xff}

var colors = map[rune]color.NRGBA{
	'c': {0x00, 0xff, 0xff, 0xff},
	'g': {0x00, 0xff, 0x00, 0xff},
	'm': {0xff, 0x00, 0xff, 0xff},
	'r': {0xff, 0x00, 0x00, 0xff},
	'y': {0xff, 0xff, 0x00, 0xff},
}

// SVG returns the icon for browsers that scale it themselves.
func SVG() string {
	hex := func(c color.NRGBA) string { return fmt.Sprintf(`#%02x%02x%02x`, c.R, c.G, c.B) }
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges">`, canvas, canvas)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="%s"/>`, canvas, canvas, hex(background))
	for y, row := range pattern {
		for x, letter := range row {
			if c, ok := colors[letter]; ok {
				fmt.Fprintf(&b, `<rect x="%d.5" y="%d.5" width="1" height="1" fill="%s"/>`, x, y, hex(c))
			}
		}
	}
	b.WriteString(`</svg>`)
	return b.String()
}

// PNG returns the icon with sides of the given number of pixels.
func PNG(side int) ([]byte, error) {
	module := side / canvas
	margin := (side - len(pattern)*module) / 2
	img := image.NewPaletted(image.Rect(0, 0, side, side), color.Palette{background})
	for y := range side {
		for x := range side {
			i, j := x-margin, y-margin
			if i < 0 || j < 0 || i >= len(pattern)*module || j >= len(pattern)*module {
				continue
			}
			if c, ok := colors[rune(pattern[j/module][i/module])]; ok {
				at := img.Palette.Index(c)
				if img.Palette[at] != color.Color(c) {
					at = len(img.Palette)
					img.Palette = append(img.Palette, c)
				}
				img.SetColorIndex(x, y, uint8(at))
			}
		}
	}
	var b bytes.Buffer
	err := png.Encode(&b, img)
	return b.Bytes(), err
}

// ICO returns the icon in the sizes that Windows shows for a page in
// tabs, lists and shortcuts.
func ICO() ([]byte, error) {
	sides := [...]int{16, 32, 48, 256}
	const headerLen, entryLen = 6, 16
	head := binary.LittleEndian.AppendUint16(nil, 0)
	head = binary.LittleEndian.AppendUint16(head, 1) // an icon, not a cursor
	head = binary.LittleEndian.AppendUint16(head, uint16(len(sides)))
	var images []byte
	for _, side := range sides {
		data, err := PNG(side)
		if err != nil {
			return nil, err
		}
		// 256 is written as 0
		head = append(head, uint8(side), uint8(side), 0, 0)
		head = binary.LittleEndian.AppendUint16(head, 1)
		head = binary.LittleEndian.AppendUint16(head, 32)
		head = binary.LittleEndian.AppendUint32(head, uint32(len(data)))
		head = binary.LittleEndian.AppendUint32(head, uint32(headerLen+entryLen*len(sides)+len(images)))
		images = append(images, data...)
	}
	return append(head, images...), nil
}
