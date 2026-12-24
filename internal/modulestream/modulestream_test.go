package modulestream

import (
	"bytes"
	"image"
	"image/color"
	"net/http/httptest"
	"testing"
)

func TestWriter(t *testing.T) {
	palette := color.Palette{color.White, color.NRGBA{R: 1, G: 2, B: 3, A: 255}}
	// a part of a larger image has rows apart in memory
	code := image.NewPaletted(image.Rect(0, 0, 5, 4), palette)
	code.SetColorIndex(1, 1, 1)
	code.SetColorIndex(3, 2, 1)
	part := code.SubImage(image.Rect(1, 1, 4, 3)).(*image.Paletted)
	want := []byte{1, 255, 255, 255, 1, 2, 3, 1, 0, 0, 0, 0, 1}

	for _, still := range []bool{false, true} {
		rec := httptest.NewRecorder()
		w := NewWriter(rec, still)
		for range 2 {
			if err := w.Write(part); err != nil {
				t.Fatal(err)
			}
		}
		if got := rec.Body.Bytes(); !bytes.Equal(got, append(bytes.Clone(want), want...)) {
			t.Errorf("wrote %v, want %v twice", got, want)
		}
		if got := rec.Header().Get(SizeHeader); got != `3x2` {
			t.Errorf("size = %q, want 3x2", got)
		}
		if got := rec.Header().Get(StillHeader) != ``; got != still {
			t.Errorf("still = %t, want %t", got, still)
		}
		if !rec.Flushed {
			t.Error("the code was not flushed")
		}
		if err := w.Write(code); err == nil {
			t.Error("a code of another size was sent")
		}
	}
	for _, colors := range []int{0, 257} {
		if _, err := Append(nil, image.NewPaletted(image.Rect(0, 0, 1, 1), make(color.Palette, colors))); err == nil {
			t.Errorf("%d colors were accepted", colors)
		}
	}
}
