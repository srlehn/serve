package jabstream

import (
	"fmt"
	"image"
	"iter"
	"math"
	"slices"
	"sort"
	"sync"

	"github.com/srlehn/jabcode/jabenc"
	"github.com/srlehn/serve/internal/barcodestream"
	"github.com/srlehn/serve/jabstream/receive"
)

// Plan is a fixed JAB Code symbol plan: the color count, the symbols and
// their error correction never change within a stream, so every frame
// shares exact geometry and byte capacity.
type Plan struct {
	// Colors is the module color count; default 8. 4 and 8 are the
	// ISO modes; the higher powers of two through 256 use the
	// extended high-color profile and need a build with the
	// jabcode_non_iso_encode tag. On real camera captures 16 colors
	// read reliably and 32 marginally; the modes above that are for
	// scanner-grade or pixel-exact digital transfer, so treat
	// everything past 8 as experimental.
	Colors  int
	Version int // square side version 1..32; default 20
	// ECC is the error correction level 1..10; the default depends on
	// the color count, see DefaultECC. A higher level repairs more
	// wrong modules and leaves fewer bytes per frame.
	ECC int
	// Area, if not zero, is a rectangle in modules, without the quiet
	// zone, that one code of a primary and docked secondary symbols
	// fills, and Version is not used. Every symbol carries a sealed
	// frame of its own, so a receiver can use those it reads when it
	// misses others.
	Area image.Point
	// Single fills Area with one symbol instead, up to the largest
	// version each way. It spends fewer modules on palettes and
	// patterns than docked symbols do, but is read whole or not at all.
	Single bool
	// QuietZone adds a white margin of Options.MarginModules around the
	// code. JAB Code does not require one, and the code can use its space.
	QuietZone bool
}

// SupportedColors lists the color modes this build accepts, in
// ascending order. The list is probed from the compiled jabcode
// encoder rather than hardcoded, so it follows whatever the
// dependency supports.
func SupportedColors() []int {
	return slices.Clone(supportedColors())
}

var supportedColors = sync.OnceValue(func() []int {
	var out []int
	for colors := 4; colors <= 256; colors *= 2 {
		if _, err := (Plan{Colors: colors, Version: 1}).opaquePlan(); err == nil {
			out = append(out, colors)
		}
	}
	return out
})

// DefaultECC returns the error correction level of a stream whose Plan
// sets none, by color count for each of SupportedColors, so that a user
// interface can name it. The levels are the stream's own and follow no
// default of ISO/IEC 23634, BSI TR-03137 or the encoder.
func DefaultECC() map[int]int {
	out := make(map[int]int)
	for _, colors := range supportedColors() {
		out[colors] = streamECC(colors)
	}
	return out
}

// streamECC is low where phones read almost every symbol whole: there a higher
// level only takes room from the data, and a symbol that is lost costs little,
// as the parts of any other replace its own.
func streamECC(colors int) int {
	switch {
	case colors == 8, colors == 16:
		return 1
	case colors >= 128:
		return 4
	}
	return 3
}

// DefaultFPS returns the frames per second of a fountain stream whose
// Options set none, by color count for each of SupportedColors, so that a
// user interface can name them: with codes that fill an area with docked
// symbols, or with those of a single symbol.
func DefaultFPS(docked bool) map[int]float64 {
	out := make(map[int]float64)
	for _, colors := range supportedColors() {
		out[colors] = fountainFPS(colors, docked)
	}
	return out
}

// fountainFPS may be more than a receiver decodes: it skips the frames that
// come while it is busy, and the parts of any others replace theirs. More
// colors take longer to decode, so that a faster stream gains less.
//
// Most cameras take 30 pictures a second. At that rate they can catch the
// display in the middle of a change for a minute on end, in the same place in
// every picture. That costs docked symbols one row, but a single one the whole
// code. At 20 a second, some pictures of a change are followed by others.
func fountainFPS(colors int, docked bool) float64 {
	switch {
	case colors == 8 && docked:
		return 30
	case colors == 8:
		return 20
	case colors >= 64:
		return 10
	}
	return 15
}

// The zero value selects the measured default: 8 colors at version
// 20x20 carry 2123 raw bytes per symbol in a 97-module square, which
// still leaves over 10 camera pixels per module on a 1024-pixel
// scanner frame. 4 colors at the same geometry carry only 1258 bytes
// with no decode-time advantage on clean frames, so they stay an
// option for hostile color conditions rather than the default.
func (p Plan) withDefaults() Plan {
	if p.Colors == 0 {
		p.Colors = 8
	}
	if p.Version == 0 && p.Area == (image.Point{}) {
		p.Version = 20
	}
	if p.ECC == 0 {
		p.ECC = streamECC(p.Colors)
	}
	return p
}

func (p Plan) opaquePlan() (*jabenc.OpaquePlan, error) {
	if p.Colors > 8 && !highColorAvailable {
		return nil, fmt.Errorf(`jabstream: %d colors need a build with the jabcode_non_iso_encode tag`, p.Colors)
	}
	options := append([]jabenc.Option{
		jabenc.WithColors(p.Colors),
		jabenc.WithModuleSize(1),
		jabenc.WithECCLevel(p.ECC),
	}, profileOptions(p.Colors)...)
	version := image.Pt(p.Version, p.Version)
	if p.Area != (image.Point{}) {
		positions, versions, err := fillArea(p.Area, p.Single)
		if err != nil {
			return nil, err
		}
		version = versions[0]
		// ECC level 0 gives a secondary its host's level
		options = append(options, jabenc.WithSymbols(positions, versions, make([]int, len(positions))))
	}
	plan, err := jabenc.NewOpaquePlan(version, options...)
	if err != nil {
		return nil, fmt.Errorf(`jabstream: %w`, err)
	}
	return plan, nil
}

// Capacity returns the payload bytes per frame a plan of one symbol can
// carry after the four envelope checksum bytes, with the defaults of
// what it leaves unset, or 0 for an invalid plan. With docked symbols,
// each takes a header and a checksum of its own from it;
// Stream.PartsPerFrame counts what is left.
func Capacity(plan Plan) int {
	p, err := plan.withDefaults().opaquePlan()
	if err != nil {
		return 0
	}
	return max(p.Capacity()-receive.SealLen, 0)
}

// Options control symbol geometry and stream pacing. The zero value
// selects the defaults noted on each field.
type Options struct {
	Plan Plan // fixed symbol plan; see Plan for its defaults

	// NewEncoder, if set, returns what encodes the codes of a plan in place
	// of the processor. It is a function of the caller, so that a program
	// without a use for a GPU does not get its libraries with this package.
	NewEncoder func(*jabenc.OpaquePlan) (Encoder, error)

	// ModulePx is the pixels per module of rendered frames; default 8.
	// Modules and a Sender leave the size to the receiving side.
	ModulePx int
	// MarginModules is the width of the quiet zone that Plan.QuietZone
	// adds, in modules per side; default 2.
	MarginModules int
	// FPS is frames per second for the motion stream. In fountain mode the
	// default depends on the plan, see DefaultFPS. Otherwise it is
	// 5, as a receiver that skips a frame of a sequential stream has to
	// wait for the next loop.
	FPS float64

	// Fountain selects fountain coding exactly as in qrstream: frames
	// carry coded parts, of which any slightly more than the message's
	// parts reconstruct the file.
	Fountain bool
	// Redundancy is the coded parts of one loop as a multiple of the
	// message's parts in fountain mode; default 2.
	Redundancy float64

	// NoEarlyName keeps the file's name and size for the end of the
	// transfer, exactly as in qrstream.
	NoEarlyName bool

	// Test marks the stream as one of a test run, which a receiver of files
	// passes over.
	Test bool

	// Still shows a file that one symbol completes as that one code,
	// which does not change, rather than as a stream. It takes the
	// smallest symbol that does, within the plan's size and in about
	// its proportions, so that its modules can be larger on the same
	// screen. Stream.Options names that symbol as the plan's Area. Docked
	// symbols are never used for it: one that a receiver cannot read
	// would keep its parts from it for good.
	Still bool
}

func (o Options) withDefaults() (Options, error) {
	o.Plan = o.Plan.withDefaults()
	if o.ModulePx == 0 {
		o.ModulePx = 8
	}
	if o.MarginModules == 0 {
		o.MarginModules = 2
	}
	if o.FPS == 0 {
		o.FPS = 5
		if o.Fountain {
			o.FPS = fountainFPS(o.Plan.Colors, o.Plan.docked())
		}
	}
	if o.Redundancy == 0 {
		o.Redundancy = 2
	}
	if o.ModulePx < 1 {
		return Options{}, fmt.Errorf(`jabstream: module size must be positive, got %d`, o.ModulePx)
	}
	if o.MarginModules < 0 {
		return Options{}, fmt.Errorf(`jabstream: margin must not be negative, got %d`, o.MarginModules)
	}
	if o.FPS <= 0 || math.IsNaN(o.FPS) || math.IsInf(o.FPS, 0) || o.FPS > 1000 {
		return Options{}, fmt.Errorf(`jabstream: frame rate must be finite and in (0,1000], got %g`, o.FPS)
	}
	if o.Redundancy < 1 || math.IsNaN(o.Redundancy) {
		return Options{}, fmt.Errorf(`jabstream: redundancy must be at least 1, got %g`, o.Redundancy)
	}
	return o, nil
}

// Stream is an encoded file framed for one symbol plan: a loop of JAB
// Code frames. Streams of one file for different plans carry parts of
// the same message, so a receiver keeps its progress when a sender
// changes plan and goes on with the parts after the last it sent.
type Stream struct {
	core    *barcodestream.Stream
	plan    *jabenc.OpaquePlan
	opt     Options
	rate    float64 // Options.FPS as given, 0 for the default of whatever plan
	symbols []symbol
	per     int // parts per frame, over all its symbols
	still   bool
}

// symbol is one symbol's place in the content of a code.
type symbol struct {
	start int // where its bytes begin
	parts int // the parts it holds, 0 if it is too small for a frame
}

// Encoder encodes the codes of one plan, as that of jabenc/gpu does.
type Encoder interface {
	// Encode returns the pictures that the plan has for the payloads.
	Encode(payloads ...[]byte) ([]image.Image, error)
	// Fallback returns why the processor does the work after all, or nil.
	Fallback() error
	Close() error
}

// Encode prepares name and data as a JAB Code frame sequence. The
// filename is stored inside the compressed container, so it costs no
// per-frame overhead and is restored verbatim by the decoder.
func Encode(name string, data []byte, options *Options) (*Stream, error) {
	var configured Options
	if options != nil {
		configured = *options
	}
	s, err := newStream(configured)
	if err != nil {
		return nil, err
	}
	var streamOptions []barcodestream.Option
	if s.opt.Fountain {
		streamOptions = append(streamOptions, barcodestream.WithFountain(s.opt.Redundancy))
	}
	if !s.opt.NoEarlyName {
		streamOptions = append(streamOptions, barcodestream.WithEarlyName())
	}
	if s.opt.Test {
		streamOptions = append(streamOptions, barcodestream.WithTest())
	}
	s.core, err = barcodestream.Encode(name, data, streamOptions...)
	if err != nil {
		return nil, err
	}
	return s.orStill()
}

// WithPlan returns a stream of the same message for another symbol
// plan, with every other option kept. A rate that was not chosen becomes the
// default of the new plan. The two share the coded message,
// so nothing is compressed or coded again, and both stay usable, also
// concurrently. A sender that changes plan goes on with FrameBytesFrom
// at the part after the last one it sent.
func (s *Stream) WithPlan(plan Plan) (*Stream, error) {
	options := s.opt
	options.Plan, options.FPS = plan, s.rate
	return s.WithOptions(options)
}

// WithOptions is WithPlan for all options but those that the coded message
// depends on: Fountain, Redundancy and Test stay what they are.
func (s *Stream) WithOptions(options Options) (*Stream, error) {
	options.Fountain, options.Redundancy, options.Test = s.opt.Fountain, s.opt.Redundancy, s.opt.Test
	next, err := newStream(options)
	if err != nil {
		return nil, err
	}
	if next.core, err = s.core.EarlyName(!options.NoEarlyName); err != nil {
		return nil, err
	}
	return next.orStill()
}

// replan returns s for another plan, without the message.
func (s *Stream) replan(plan Plan) (*Stream, error) {
	options := s.opt
	options.Plan, options.FPS = plan, s.rate
	return newStream(options)
}

// orStill returns the stream that shows s's file as one still code, if
// the options ask for it and one symbol within the plan's size completes
// the file, or else s.
func (s *Stream) orStill() (*Stream, error) {
	if !s.opt.Still {
		return s, nil
	}
	largest, err := s.replan(s.opt.Plan.smallest(func(Plan) bool { return false }))
	if err != nil {
		return nil, err
	}
	need, ok := s.core.FirstParts(largest.per)
	if !ok {
		return s, nil
	}
	still, err := s.replan(s.opt.Plan.smallest(func(p Plan) bool {
		// a symbol too small for a frame is an error
		still, err := s.replan(p)
		return err == nil && still.per >= need
	}))
	if err != nil {
		return nil, err
	}
	still.core, still.still = s.core, true
	return still, nil
}

// smallest returns the plan of the smallest single symbol for which fits
// holds, in p's proportions and at most of its size, or of the largest
// if it holds for none.
func (p Plan) smallest(fits func(Plan) bool) Plan {
	whole := p.Area
	if whole == (image.Point{}) {
		whole = image.Pt(side(p.Version), side(p.Version))
	}
	long, least := max(whole.X, whole.Y), side(minVersion)
	scaled := func(length int) Plan {
		single := p
		single.Version, single.Single = 0, true
		single.Area = image.Pt(max(whole.X*length/long, least), max(whole.Y*length/long, least))
		return single
	}
	return scaled(least + sort.Search(long-least, func(i int) bool { return fits(scaled(least + i)) }))
}

// newStream resolves the options and their symbol plan; the caller
// sets the message.
func newStream(options Options) (*Stream, error) {
	rate := options.FPS
	options, err := options.withDefaults()
	if err != nil {
		return nil, err
	}
	plan, err := options.Plan.opaquePlan()
	if err != nil {
		return nil, err
	}
	options.Plan.ECC = plan.ECCLevel()
	s := &Stream{plan: plan, opt: options, rate: rate}
	start := 0
	for i, capacity := range plan.SymbolCapacities() {
		parts := receive.DockedParts(capacity)
		if i == 0 {
			if parts, err = barcodestream.PartsPerFrame(capacity - receive.SealLen); err != nil {
				return nil, err
			}
		}
		s.symbols = append(s.symbols, symbol{start, parts})
		s.per += parts
		start += capacity
	}
	return s, nil
}

// Options returns the settings the stream was encoded with, every
// default resolved to its value.
func (s *Stream) Options() Options {
	return s.opt
}

// MessageBytes returns the size of the file as it is sent, compressed
// and with its name: what a receiver must get, and so what counts for
// the goodput of a transfer.
func (s *Stream) MessageBytes() int {
	return s.core.Parts() * barcodestream.PartLen
}

// Still reports whether the stream is one code that does not change, see
// Options.Still.
func (s *Stream) Still() bool {
	return s.still
}

// loopParts returns the parts in one loop, for a still code its own.
func (s *Stream) loopParts() uint64 {
	if s.still {
		return min(s.core.LoopParts(), uint64(s.per))
	}
	return s.core.LoopParts()
}

// NumFrames returns the number of JAB codes in one loop iteration.
func (s *Stream) NumFrames() int {
	per := uint64(s.per)
	return int((s.loopParts() + per - 1) / per)
}

// PartsPerFrame returns the message or coded parts one frame carries.
func (s *Stream) PartsPerFrame() int {
	return s.per
}

// FileID identifies this stream; the decoder uses it to group frames
// and to verify the reassembled payload.
func (s *Stream) FileID() uint32 {
	return s.core.FileID()
}

// FrameBytes yields the sealed content of each frame in loop order: the
// raw qS frame followed by its envelope checksum, and for a code of
// docked symbols a sealed docked frame for every further symbol, with
// zero bytes up to the next symbol's. Every yielded slice is freshly
// allocated, so callers may retain them.
func (s *Stream) FrameBytes() iter.Seq[[]byte] {
	return func(yield func([]byte) bool) {
		for f := range s.frames(0) {
			if !yield(f.sealed) {
				return
			}
		}
	}
}

// FrameBytesFrom yields one loop like FrameBytes, each frame with the
// index of its first part, starting at the part first, modulo the
// loop's parts. A still code always starts at part 0.
func (s *Stream) FrameBytesFrom(first uint64) iter.Seq2[uint64, []byte] {
	return func(yield func(uint64, []byte) bool) {
		for f := range s.frames(first) {
			if !yield(f.part, f.sealed) {
				return
			}
		}
	}
}

// codeFrame is the content of one code: the parts from part on, in the
// sealed frames of its symbols.
type codeFrame struct {
	part   uint64
	parts  []int // of each frame
	sealed []byte
}

// frames yields one loop of codes starting at the part first, modulo
// the loop's parts.
func (s *Stream) frames(first uint64) iter.Seq[codeFrame] {
	return func(yield func(codeFrame) bool) {
		loop := s.loopParts()
		if loop == 0 {
			return
		}
		part := first % loop
		if s.still {
			part = 0
		}
		for sent := uint64(0); sent < loop; {
			f := codeFrame{part: part}
			for _, symbol := range s.symbols {
				n := min(uint64(symbol.parts), loop-part, loop-sent)
				if n == 0 {
					continue
				}
				f.sealed = append(f.sealed, make([]byte, symbol.start-len(f.sealed))...)
				frame := s.core.Frame(part, int(n))
				if len(f.parts) == 0 {
					frame = receive.Seal(frame)
				} else {
					frame = receive.SealDocked(frame, int(part-f.part))
				}
				f.sealed = append(f.sealed, frame...)
				f.parts = append(f.parts, int(n))
				sent += n
				part = (part + n) % loop
				if part == 0 {
					// docked frames count on from the code's first part,
					// so the start of the loop waits for the next code
					break
				}
			}
			if !yield(f) {
				return
			}
		}
	}
}
