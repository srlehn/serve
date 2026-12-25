package receive

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"sync"

	"github.com/srlehn/serve/internal/barcodestream"
)

const (
	// A Sequence looks for the code of a docked frame among this many codes
	// before and after the last one it knows. Codes come out of order from
	// decoders that work side by side; and after it the camera may have missed
	// all for a second or two. Each code tried is a chance for content that is
	// none to pass the checksum, so they are no more than that takes.
	codesBefore = 8
	codesAfter  = 64
)

// Sequence follows the codes of a sender, so that docked symbols count without
// the primary of their code. A camera whose picture is taken while the display
// changes loses the row of symbols that changes, and those above and below it
// belong to two codes. If the primary is in the lost row, no symbol that read
// names the stream. But the codes follow one another with the same number of
// parts, so the few headers that it can have are known from a code read before,
// and the checksum tells which one it is.
//
// The zero value is ready for use, and safe for concurrent use. A Receiver has
// one of its own.
type Sequence struct {
	mu    sync.Mutex
	code  []byte // the header of the last code known, nil before the first
	first uint32 // the first part of that code
	// parts counts those of each frame in a code, by the frame's offset
	parts map[int]int
	// apart is a multiple of the parts from one code to the next: the
	// greatest common divisor of the steps seen, 0 before the first.
	apart int
}

// Complete takes the content of a code, or of the symbols read of it, joined in
// docking order. If symbols in it need the header of a code read before, it
// returns the content with a header in every frame, for the functions of this
// package that take a content. Otherwise it returns the content as it is.
func (s *Sequence) Complete(content []byte) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	var frames [][]byte
	completed := false
	for f := range walk(content, s) {
		s.follow(f)
		frames = append(frames, f.raw)
		completed = completed || f.completed
	}
	if !completed {
		return content
	}
	var whole []byte
	for _, raw := range frames {
		whole = append(whole, Seal(bytes.Clone(raw))...)
	}
	return whole
}

// follow learns from a frame that verified.
func (s *Sequence) follow(f frame) {
	first, ok := barcodestream.FrameSeq(f.raw)
	if !ok {
		return // sealed, but of no known format
	}
	first -= uint32(f.offset)
	code := barcodestream.HeaderAfter(f.raw, -f.offset)
	n := barcodestream.FrameParts(f.raw)
	known, ok := s.parts[f.offset]
	if s.code == nil || !barcodestream.SameStream(code, s.code) || ok && known != n {
		// another stream, or the sender has changed the size of its codes
		s.parts = make(map[int]int)
		s.apart = 0
	} else if first > s.first {
		for step := int(first - s.first); step != 0; {
			s.apart, step = step, s.apart%step
		}
	}
	s.code, s.first = code, first
	s.parts[f.offset] = n
}

// step returns the number of parts from one code to the next.
func (s *Sequence) step() int {
	end := 0
	for offset, n := range s.parts {
		end = max(end, offset+n)
	}
	// The last symbols may be out of the picture all the time. Then the codes
	// are further apart than those seen reach, and their steps tell how far.
	if s.apart > end && s.apart%end != 0 {
		return s.apart
	}
	return end
}

// header returns the header for a docked frame, of which content has the parts
// and the checksum, and how many bytes its parts are, or 0 if it is of no code
// near the last one.
func (s *Sequence) header(offset int, content []byte) (header []byte, size int) {
	size = s.parts[offset] * barcodestream.PartLen
	if size == 0 || size+SealLen > len(content) {
		return nil, 0
	}
	step := s.step()
	sum := binary.BigEndian.Uint32(content[size:])
	for i := -codesBefore; i <= codesAfter; i++ {
		header = barcodestream.HeaderAfter(s.code, i*step+offset)
		if crc32.Update(crc32.Checksum(header, crcTable), crcTable, content[:size]) == sum {
			return header, size
		}
	}
	return nil, 0
}
