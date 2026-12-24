//go:build !(js && wasm)

package jabstream

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"io"
	"math"
	"strings"
	"unicode"
)

// maxGIFFPS is the rate at two hundredths of a second. Viewers slow a shorter
// delay down.
const maxGIFFPS = 50

// PictureOptions configures the pictures of a stream's codes.
type PictureOptions struct {
	// ModulePx is the size of a module in pixels, 0 for the stream's own.
	ModulePx int
	// FPS is how many codes a GIF shows a second, 0 for the stream's own
	// rate. It can be at most 50.
	FPS float64
	// Codes is how many codes a GIF repeats, 0 for the loop of the stream.
	// EnoughCodes tells a good number for a fountain stream.
	Codes int
	// Note is a text that the picture carries about itself.
	Note string
	// Parallel is how many codes are encoded at once, 0 for a quarter of
	// the cores.
	Parallel int
}

func (s *Stream) pictureOptions(options PictureOptions) (PictureOptions, error) {
	options.ModulePx = cmp.Or(options.ModulePx, s.opt.ModulePx)
	options.FPS = cmp.Or(options.FPS, s.opt.FPS)
	options.Codes = cmp.Or(options.Codes, s.NumFrames())
	options.Parallel = cmp.Or(options.Parallel, encoders())
	if options.ModulePx < 1 || options.Codes < 1 || !(options.FPS > 0) {
		return options, fmt.Errorf("jabstream: no picture has %d codes, %d pixels a module and %g codes a second", options.Codes, options.ModulePx, options.FPS)
	}
	if options.FPS > maxGIFFPS {
		return options, fmt.Errorf("jabstream: a GIF shows at most %d codes a second", maxGIFFPS)
	}
	options.Note = printable(options.Note)
	return options, nil
}

// printable replaces the control characters, of which neither format allows
// every one in a text.
func printable(note string) string {
	return strings.Map(func(c rune) rune {
		if unicode.IsControl(c) {
			return ' '
		}
		return c
	}, note)
}

// EnoughCodes returns how many codes a receiver needs that sees each of them
// once and misses every third.
func (s *Stream) EnoughCodes() int {
	if s.still {
		return 1
	}
	needed := (s.core.Parts() + s.per - 1) / s.per
	return (3*needed + 1) / 2
}

// WriteGIF writes the codes from the start of the loop as a GIF that repeats
// them, in their exact colors. It holds only the codes that it encodes at the
// moment, whatever their number.
func (s *Stream) WriteGIF(ctx context.Context, w io.Writer, options PictureOptions) error {
	options, err := s.pictureOptions(options)
	if err != nil {
		return err
	}
	written, tick := 0, 0
	for code, err := range s.Codes(ctx, 0, options.Parallel) {
		if err != nil {
			return fmt.Errorf("jabstream: code %d: %w", written, err)
		}
		written++
		// each code ends at the hundredth of a second nearest to its due
		// time, so that the rate stays right over all of them
		end := int(math.Round(float64(written) * 100 / options.FPS))
		header, picture, err := gifPicture(enlarge(code.Modules, options.ModulePx), end-tick)
		if err != nil {
			return err
		}
		tick = end
		if written == 1 {
			picture = append(append(header, gifLoop...), picture...)
		}
		if written == options.Codes || s.still {
			picture = append(gifNote(picture, options.Note), gifTrailer)
		}
		if _, err := w.Write(picture); err != nil {
			return err
		}
		if written == options.Codes {
			return nil
		}
	}
	if s.still && written == 1 {
		return nil
	}
	return cmp.Or(ctx.Err(), errors.New(`jabstream: the stream has no codes`))
}

// GIFSize returns about how many bytes WriteGIF writes, from the first code:
// the codes of a stream look alike to a compressor.
func (s *Stream) GIFSize(options PictureOptions) (int64, error) {
	options, err := s.pictureOptions(options)
	if err != nil {
		return 0, err
	}
	code, err := s.firstCode()
	if err != nil {
		return 0, err
	}
	header, picture, err := gifPicture(enlarge(code, options.ModulePx), 1)
	return int64(len(header)+len(options.Note)) + int64(len(picture))*int64(options.Codes), err
}

func (s *Stream) firstCode() (*image.Paletted, error) {
	for sealed := range s.FrameBytes() {
		return s.Modules(sealed)
	}
	return nil, errors.New(`jabstream: the stream has no codes`)
}

const gifTrailer = 0x3b

// gifLoop is the extension that makes a viewer repeat all pictures forever.
const gifLoop = "\x21\xff\x0bNETSCAPE2.0\x03\x01\x00\x00\x00"

// gifPicture encodes one picture of a GIF. The header, with the colors, is the
// same for all codes of a stream. Go's encoder takes only a whole GIF, with
// all of its pictures in memory.
func gifPicture(code *image.Paletted, delay int) (header, picture []byte, err error) {
	var out bytes.Buffer
	err = gif.EncodeAll(&out, &gif.GIF{
		Image: []*image.Paletted{code}, Delay: []int{min(delay, math.MaxUint16)},
		Config: image.Config{ColorModel: color.Model(code.Palette), Width: code.Rect.Dx(), Height: code.Rect.Dy()},
	})
	if err != nil {
		return nil, nil, err
	}
	const fixed = 13 // signature and screen descriptor, whose flags tell the size of the color table
	data := out.Bytes()
	size := fixed + 3<<(data[10]&7+1)
	return data[:size:size], data[size : len(data)-1], nil
}

func gifNote(out []byte, note string) []byte {
	if note == `` {
		return out
	}
	out = append(out, 0x21, 0xfe)
	for len(note) > 0 {
		n := min(len(note), math.MaxUint8)
		out = append(append(out, byte(n)), note[:n]...)
		note = note[n:]
	}
	return append(out, 0)
}

// WritePNG is WriteCodePNG for the first code, which for a still stream is all
// there is.
func (s *Stream) WritePNG(w io.Writer, options PictureOptions) error {
	code, err := s.firstCode()
	if err != nil {
		return err
	}
	options.ModulePx = cmp.Or(options.ModulePx, s.opt.ModulePx)
	return WriteCodePNG(w, code, options)
}

// WriteCodePNG writes a code of one pixel a module, as Plain and
// Stream.Modules return it, as a PNG in its exact colors. Of the options it
// uses ModulePx, where 0 stands for 1, and Note.
func WriteCodePNG(w io.Writer, code *image.Paletted, options PictureOptions) error {
	options.ModulePx = cmp.Or(options.ModulePx, 1)
	if options.ModulePx < 0 {
		return fmt.Errorf("jabstream: no picture has %d pixels a module", options.ModulePx)
	}
	var out bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&out, enlarge(code, options.ModulePx)); err != nil {
		return err
	}
	const header = 8 + 4 + 4 + 13 + 4 // signature and IHDR, which comes first
	data := out.Bytes()
	// Go's encoder does not say that the colors are sRGB, and a viewer should
	// not have to guess.
	picture := pngChunk(bytes.Clone(data[:header]), `sRGB`, "\x00")
	if options.Note != `` {
		picture = pngChunk(picture, `iTXt`, "Description\x00\x00\x00\x00\x00"+printable(options.Note))
	}
	_, err := w.Write(append(picture, data[header:]...))
	return err
}

func pngChunk(out []byte, kind, data string) []byte {
	out = binary.BigEndian.AppendUint32(out, uint32(len(data)))
	start := len(out)
	out = append(append(out, kind...), data...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(out[start:]))
}
