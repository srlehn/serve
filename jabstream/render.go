package jabstream

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"iter"
)

// Frames yields the symbols of one loop iteration in order, rendered
// on demand; nothing is kept beyond the yielded frame, and breaking
// out of the loop stops rendering. Iteration stops after yielding the
// first error. All frames of a stream share one fixed plan, so
// geometry and finder positions stay static for a scanning camera.
// The white margin around the symbol is the quiet zone, unless the plan
// leaves it out.
func (s *Stream) Frames() iter.Seq2[image.Image, error] {
	return func(yield func(image.Image, error) bool) {
		i := 0
		for sealed := range s.FrameBytes() {
			img, err := s.Render(sealed)
			if err != nil {
				yield(nil, fmt.Errorf(`jabstream: frame %d: %w`, i, err))
				return
			}
			if !yield(img, nil) {
				return
			}
			i++
		}
	}
}

// Render draws one sealed frame of the stream, as FrameBytesFrom yields
// it, as a symbol inside its quiet zone, if any. It is safe for
// concurrent use, so a sender can render frames ahead on several cores.
func (s *Stream) Render(sealed []byte) (image.Image, error) {
	symbol, err := s.plan.Encode(sealed)
	if err != nil {
		return nil, err
	}
	return withMargin(symbol, s.margin()), nil
}

// ImageDimensions returns the fixed pixel size every rendered frame
// shares, including the margin.
func (s *Stream) ImageDimensions() image.Point {
	d := s.plan.ImageDimensions()
	m := 2 * s.margin()
	return image.Pt(d.X+m, d.Y+m)
}

// FPS returns the configured display rate of the motion stream.
func (s *Stream) FPS() float64 {
	return s.opt.FPS
}

// margin returns the width of the quiet zone in pixels.
func (s *Stream) margin() int {
	if s.opt.Plan.NoQuietZone {
		return 0
	}
	return s.opt.MarginModules * s.opt.ModulePx
}

func withMargin(symbol image.Image, margin int) image.Image {
	if margin <= 0 {
		return symbol
	}
	bounds := symbol.Bounds()
	framed := image.NewRGBA(image.Rect(0, 0, bounds.Dx()+2*margin, bounds.Dy()+2*margin))
	draw.Draw(framed, framed.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(framed, image.Rect(margin, margin, margin+bounds.Dx(), margin+bounds.Dy()),
		symbol, bounds.Min, draw.Src)
	return framed
}
