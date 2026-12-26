package qrstream

import (
	"fmt"
	"iter"
	"math"

	"github.com/srlehn/serve/internal/barcodestream"
)

// Options control symbol geometry and stream pacing. The zero value
// selects the defaults noted on each field.
type Options struct {
	Version  int     // QR symbol version 1..40; default 25
	Level    Level   // EC level; default Q
	ModulePx int     // rendered pixels per module; default 8
	FPS      float64 // frames per second for the motion stream; default 2

	// Fountain selects fountain coding (FORMAT.md, flags bit 0): frames
	// carry coded parts, of which any slightly more than the message's
	// parts reconstruct the file - a receiver that misses a frame never
	// waits a full loop for it.
	Fountain bool
	// Redundancy is the coded parts of one loop as a multiple of the
	// message's parts in fountain mode; default 2 (the factor txqr
	// validated on real cameras).
	Redundancy float64

	// NoEarlyName keeps the file's name and size for the end of the
	// transfer. Otherwise a fountain stream spends one part in 512 on them,
	// so that a receiver shows them while it collects the file.
	NoEarlyName bool

	// Still shows a file that one symbol completes as that one code,
	// which does not change, rather than as a stream. It takes the
	// smallest version up to Version that does, so that its modules can
	// be larger on the same screen.
	Still bool
}

func (o Options) withDefaults() (Options, error) {
	if o.Version == 0 {
		o.Version = 25
	}
	if o.ModulePx == 0 {
		o.ModulePx = 8
	}
	if o.FPS == 0 {
		// 2 fps: the slowest ladder stage needs about 310 ms on a
		// 1600x1200 still, and a scanner that misses a frame waits a
		// full loop for it to come around.
		o.FPS = 2
	}
	if o.Redundancy == 0 {
		o.Redundancy = 2
	}
	if Capacity(o.Version, o.Level) == 0 {
		return Options{}, fmt.Errorf("qrstream: invalid version %d / level %s", o.Version, o.Level)
	}
	if o.ModulePx < 1 {
		return Options{}, fmt.Errorf("qrstream: module size must be positive, got %d", o.ModulePx)
	}
	if o.FPS <= 0 || math.IsNaN(o.FPS) || math.IsInf(o.FPS, 0) || o.FPS > 1000 {
		return Options{}, fmt.Errorf("qrstream: frame rate must be finite and in (0,1000], got %g", o.FPS)
	}
	if o.Redundancy < 1 || math.IsNaN(o.Redundancy) {
		return Options{}, fmt.Errorf("qrstream: redundancy must be at least 1, got %g", o.Redundancy)
	}
	return o, nil
}

// Stream is an encoded file: a fixed sequence of QR frames meant to be
// displayed in a repeating loop.
type Stream struct {
	core  *barcodestream.Stream
	opt   Options
	still bool
}

// Encode prepares name and data as a QR frame sequence. The filename is
// stored inside the compressed container, so it costs no per-frame overhead
// and is restored verbatim by the decoder.
func Encode(name string, data []byte, options *Options) (*Stream, error) {
	var configured Options
	if options != nil {
		configured = *options
	}
	configured, err := configured.withDefaults()
	if err != nil {
		return nil, err
	}

	var streamOptions []barcodestream.Option
	if configured.Fountain {
		streamOptions = append(streamOptions, barcodestream.WithFountain(configured.Redundancy))
	}
	if !configured.NoEarlyName {
		streamOptions = append(streamOptions, barcodestream.WithEarlyName())
	}
	per, err := barcodestream.PartsPerFrame(Capacity(configured.Version, configured.Level))
	if err != nil {
		return nil, err
	}
	core, err := barcodestream.Encode(name, data, streamOptions...)
	if err != nil {
		return nil, err
	}
	return newStream(core, configured, per), nil
}

// WithOptions returns a stream of the same message with other options. The two
// share the coded message, so nothing is compressed or coded again, and
// Fountain and Redundancy, which it depends on, stay what they are.
func (s *Stream) WithOptions(options Options) (*Stream, error) {
	options.Fountain, options.Redundancy = s.opt.Fountain, s.opt.Redundancy
	options, err := options.withDefaults()
	if err != nil {
		return nil, err
	}
	per, err := barcodestream.PartsPerFrame(Capacity(options.Version, options.Level))
	if err != nil {
		return nil, err
	}
	core, err := s.core.EarlyName(!options.NoEarlyName)
	if err != nil {
		return nil, err
	}
	return newStream(core, options, per), nil
}

// newStream returns the stream of a coded message in codes of per parts, or in
// one that stays, see Options.Still.
func newStream(core *barcodestream.Stream, options Options, per int) *Stream {
	s := &Stream{core: core, opt: options}
	if !options.Still {
		return s
	}
	need, ok := core.FirstParts(per)
	if !ok {
		return s
	}
	s.still = true
	for version := range options.Version {
		// a symbol too small for a frame holds no parts
		if n, _ := barcodestream.PartsPerFrame(Capacity(version, options.Level)); n >= need {
			s.opt.Version = version
			break
		}
	}
	return s
}

// Still reports whether the stream is one code that does not change, see
// Options.Still.
func (s *Stream) Still() bool {
	return s.still
}

func (s *Stream) capacity() int {
	return Capacity(s.opt.Version, s.opt.Level)
}

// NumFrames returns the number of QR symbols in one loop iteration.
func (s *Stream) NumFrames() int {
	if s.still {
		return 1
	}
	n, _ := s.core.NumFrames(s.capacity())
	return n
}

// FPS returns the configured display rate of the motion stream.
func (s *Stream) FPS() float64 {
	return s.opt.FPS
}

// FileID identifies this stream; the decoder uses it to group frames
// and to verify the reassembled payload.
func (s *Stream) FileID() uint32 {
	return s.core.FileID()
}

// FrameBytes yields the raw symbol content of each frame in loop order.
func (s *Stream) FrameBytes() iter.Seq[[]byte] {
	return func(yield func([]byte) bool) {
		for _, raw := range s.core.Frames(s.capacity(), 0) {
			if !yield(raw) || s.still {
				return
			}
		}
	}
}
