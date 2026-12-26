package jabstream

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"iter"
	"slices"

	"github.com/srlehn/jabcode/jabenc"
)

// Frames yields the symbols of one loop iteration in order, encoded a
// little ahead as by Codes, and breaking out of the loop stops that.
// Iteration stops after yielding the first error. All frames of a stream
// share one fixed plan, so geometry and finder positions stay static for a
// scanning camera.
// The white margin around the symbol is the quiet zone, if the plan has
// one.
func (s *Stream) Frames() iter.Seq2[*image.Paletted, error] {
	return func(yield func(*image.Paletted, error) bool) {
		i, frames := 0, s.NumFrames()
		for code, err := range s.Codes(context.Background(), 0, 1) {
			if err != nil {
				yield(nil, fmt.Errorf(`jabstream: frame %d: %w`, i, err))
				return
			}
			if i++; !yield(enlarge(code.Modules, s.opt.ModulePx), nil) || i == frames {
				return
			}
		}
	}
}

// Render draws one sealed frame of the stream, as FrameBytesFrom yields
// it, as a symbol inside its quiet zone, if any, with Options.ModulePx
// pixels for each module. It is safe for concurrent use, so a sender can
// render frames ahead on several cores.
func (s *Stream) Render(sealed []byte) (*image.Paletted, error) {
	modules, err := s.Modules(sealed)
	if err != nil {
		return nil, err
	}
	return enlarge(modules, s.opt.ModulePx), nil
}

// Modules is Render with one pixel for each module, for a caller that
// scales the code itself. The size of a module costs nothing here, while
// the pixels to draw and to pass on grow with its square.
func (s *Stream) Modules(sealed []byte) (*image.Paletted, error) {
	img, err := s.plan.Encode(sealed)
	if err != nil {
		return nil, err
	}
	return s.modules(img)
}

// modules returns what the encoder drew with the quiet zone, if any.
func (s *Stream) modules(img image.Image) (*image.Paletted, error) {
	code, ok := img.(*image.Paletted)
	if !ok {
		return nil, fmt.Errorf(`jabstream: the encoder drew a %T without a palette`, img)
	}
	return withMargin(code, s.margin())
}

// SymbolPlan returns the plan that Modules encodes with, for an encoder that
// takes the processor's place, as that of jabcode's jabenc/gpu. The quiet zone is
// not in it.
func (s *Stream) SymbolPlan() *jabenc.OpaquePlan {
	return s.plan
}

// ImageDimensions returns the fixed pixel size every rendered frame
// shares, including the margin.
func (s *Stream) ImageDimensions() image.Point {
	margin := 2 * s.margin()
	return s.plan.ModuleDimensions().Add(image.Pt(margin, margin)).Mul(s.opt.ModulePx)
}

// FPS returns the configured display rate of the motion stream.
func (s *Stream) FPS() float64 {
	return s.opt.FPS
}

// margin returns the width of the quiet zone in modules.
func (s *Stream) margin() int {
	if !s.opt.Plan.QuietZone {
		return 0
	}
	return s.opt.MarginModules
}

// withMargin adds a white margin, and white to the palette of a code that
// has none.
func withMargin(code *image.Paletted, margin int) (*image.Paletted, error) {
	if margin <= 0 {
		return code, nil
	}
	palette := code.Palette
	white := palette.Index(color.White)
	if color.RGBAModel.Convert(palette[white]) != color.RGBAModel.Convert(color.White) {
		if len(palette) == 256 {
			return nil, fmt.Errorf(`jabstream: no room for white in a palette of %d colors`, len(palette))
		}
		white = len(palette)
		palette = append(slices.Clip(palette), color.White)
	}
	size := code.Rect.Size()
	framed := image.NewPaletted(image.Rect(0, 0, size.X+2*margin, size.Y+2*margin), palette)
	for i := range framed.Pix {
		framed.Pix[i] = uint8(white)
	}
	for y := range size.Y {
		copy(framed.Pix[(y+margin)*framed.Stride+margin:], code.Pix[y*code.Stride:][:size.X])
	}
	return framed, nil
}

// enlarge draws each pixel of code as a square of px pixels a side.
func enlarge(code *image.Paletted, px int) *image.Paletted {
	if px == 1 {
		return code
	}
	size := code.Rect.Size()
	large := image.NewPaletted(image.Rect(0, 0, size.X*px, size.Y*px), code.Palette)
	for y := range size.Y {
		rows := large.Pix[y*px*large.Stride:][:px*large.Stride]
		for x, index := range code.Pix[y*code.Stride:][:size.X] {
			for i := range px {
				rows[x*px+i] = index
			}
		}
		for i := 1; i < px; i++ {
			copy(rows[i*large.Stride:], rows[:large.Stride])
		}
	}
	return large
}
