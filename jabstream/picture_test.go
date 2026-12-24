//go:build !(js && wasm)

package jabstream

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/draw"
	"image/gif"
	"image/png"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func pixels(img image.Image) []byte {
	out := image.NewRGBA(image.Rectangle{Max: img.Bounds().Size()})
	draw.Draw(out, out.Rect, img, img.Bounds().Min, draw.Src)
	return out.Pix
}

func TestPictures(t *testing.T) {
	data := make([]byte, 1500)
	rand.NewChaCha8([32]byte{2}).Read(data)
	note := strings.Repeat("über\n", 100)
	for _, colors := range SupportedColors() {
		if colors > 256 {
			continue
		}
		st, err := Encode(`f.bin`, data, &Options{Plan: Plan{Colors: colors, Version: 8}, ModulePx: 2, FPS: 15, Fountain: true})
		if err != nil {
			t.Fatal(err)
		}
		options := PictureOptions{ModulePx: 3, Codes: st.EnoughCodes(), Note: note, Parallel: 4}
		var out bytes.Buffer
		if err := st.WriteGIF(t.Context(), &out, options); err != nil {
			t.Fatal(err)
		}
		size, err := st.GIFSize(options)
		if real := int64(out.Len()); err != nil || size < real*9/10 || size > real*11/10 {
			t.Errorf("%d colors: size %d, %v, want about %d", colors, size, err, real)
		}
		if !strings.Contains(strings.ReplaceAll(out.String(), "\xff", ``), strings.ReplaceAll(note, "\n", ` `)[:200]) {
			t.Errorf("%d colors: the note is missing", colors)
		}
		film, err := gif.DecodeAll(&out)
		if err != nil {
			t.Fatal(err)
		}
		if len(film.Image) != options.Codes || film.LoopCount != 0 || !slices.Equal(film.Delay[:3], []int{7, 6, 7}) {
			t.Fatalf("%d colors: %d codes, loop count %d, delays %v, want %d codes", colors, len(film.Image), film.LoopCount, film.Delay, options.Codes)
		}
		i := 0
		for code, err := range st.Codes(t.Context(), 0, 2) {
			if err != nil || !bytes.Equal(pixels(film.Image[i]), pixels(enlarge(code.Modules, 3))) {
				t.Fatalf("%d colors: code %d has other pixels, %v", colors, i, err)
			}
			if i++; i == len(film.Image) {
				break
			}
		}

		still, err := Encode(`f.bin`, []byte(`payload`), &Options{Plan: Plan{Colors: colors, Version: 20}, Still: true})
		if err != nil {
			t.Fatal(err)
		}
		if still.EnoughCodes() != 1 {
			t.Errorf("%d codes of a still stream", still.EnoughCodes())
		}
		out.Reset()
		if err := still.WritePNG(&out, PictureOptions{ModulePx: 4, Note: note}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), `sRGB`) || !strings.Contains(out.String(), strings.ReplaceAll(note, "\n", ` `)) {
			t.Errorf("%d colors: the PNG lacks its color space or its note", colors)
		}
		code, err := still.firstCode()
		if err != nil {
			t.Fatal(err)
		}
		if picture, err := png.Decode(&out); err != nil || !bytes.Equal(pixels(picture), pixels(enlarge(code, 4))) {
			t.Errorf("%d colors: the PNG has other pixels, %v", colors, err)
		}
		if err := still.WriteGIF(t.Context(), &out, PictureOptions{Codes: 3}); err != nil {
			t.Fatal(err)
		}
		if film, err := gif.DecodeAll(&out); err != nil || len(film.Image) != 1 {
			t.Errorf("%d colors: a GIF of a still stream: %v", colors, err)
		}
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.ErrUnsupported }

func TestPicturesRefused(t *testing.T) {
	st, err := Encode(`f.bin`, make([]byte, 1500), &Options{Plan: smallPlan, FPS: 60})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	for _, options := range []PictureOptions{{}, {FPS: -1}, {FPS: 5, ModulePx: -1}, {FPS: 5, Codes: -1}} {
		if err := st.WriteGIF(t.Context(), &out, options); err == nil || out.Len() != 0 {
			t.Errorf("%+v: %v with %d bytes written", options, err, out.Len())
		}
	}
	if err := st.WriteGIF(t.Context(), failingWriter{}, PictureOptions{FPS: 5}); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("a writer that fails: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := st.WriteGIF(ctx, &out, PictureOptions{FPS: 5}); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
	if err := st.WritePNG(&out, PictureOptions{}); err != nil {
		t.Errorf("a PNG at a rate that no GIF has: %v", err)
	}
	if err := st.WritePNG(&out, PictureOptions{ModulePx: -1}); err == nil {
		t.Error("a PNG with less than no pixels")
	}

	plain, err := Plain(`a text`, &Options{Plan: smallPlan})
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := WriteCodePNG(&out, plain, PictureOptions{}); err != nil {
		t.Fatal(err)
	}
	if picture, err := png.Decode(&out); err != nil || !bytes.Equal(pixels(picture), pixels(plain)) {
		t.Errorf("the PNG of a plain code has other pixels, %v", err)
	}
}
