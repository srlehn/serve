package icon

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"image/png"
	"testing"
)

func TestPNG(t *testing.T) {
	for _, side := range []int{16, 32, 48, 180, 256} {
		data, err := PNG(side)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if got := img.Bounds().Size(); got.X != side || got.Y != side {
			t.Errorf("%d: size %v", side, got)
		}
		module := side / canvas
		margin := (side - len(pattern)*module) / 2
		for y, row := range pattern {
			for x, letter := range row {
				want, ok := colors[letter]
				if !ok {
					want = background
				}
				// the first and the last pixel of the module
				for _, d := range []int{0, module - 1} {
					r, g, b, _ := img.At(margin+x*module+d, margin+y*module+d).RGBA()
					if uint8(r>>8) != want.R || uint8(g>>8) != want.G || uint8(b>>8) != want.B {
						t.Fatalf("%d: module %d,%d is not %v", side, x, y, want)
					}
				}
			}
		}
	}
}

func TestICOHoldsItsImages(t *testing.T) {
	ico, err := ICO()
	if err != nil {
		t.Fatal(err)
	}
	n := int(binary.LittleEndian.Uint16(ico[4:]))
	if n == 0 || binary.LittleEndian.Uint16(ico[2:]) != 1 {
		t.Fatalf("header % x", ico[:6])
	}
	end := 6 + 16*n
	for i := range n {
		entry := ico[6+16*i:]
		size, at := int(binary.LittleEndian.Uint32(entry[8:])), int(binary.LittleEndian.Uint32(entry[12:]))
		if at != end || at+size > len(ico) {
			t.Fatalf("image %d at %d with %d bytes, want it at %d", i, at, size, end)
		}
		config, err := png.DecodeConfig(bytes.NewReader(ico[at : at+size]))
		if err != nil || uint8(config.Width) != entry[0] || uint8(config.Height) != entry[1] {
			t.Errorf("image %d: %dx%d, %v, want %d", i, config.Width, config.Height, err, entry[0])
		}
		end = at + size
	}
	if end != len(ico) {
		t.Errorf("%d bytes after the images", len(ico)-end)
	}
}

func TestSVGIsWellFormed(t *testing.T) {
	var svg struct {
		XMLName xml.Name `xml:"http://www.w3.org/2000/svg svg"`
		Rects   []struct {
			Fill string `xml:"fill,attr"`
		} `xml:"rect"`
	}
	if err := xml.Unmarshal([]byte(SVG()), &svg); err != nil {
		t.Fatal(err)
	}
	if len(svg.Rects) < 2 {
		t.Errorf("%d modules", len(svg.Rects)-1)
	}
}
