// Package receive is the receiving half of jabstream: it opens sealed
// JAB frames and reassembles the files they carry. Decoding symbol
// images is left to the caller's JAB Code reader, and the package
// imports only the standard library and github.com/klauspost/compress,
// so a native app can embed it beside its own jabcode build without
// serve's encoder, HTTP or image code.
//
// A Receiver is for an app that receives files for as long as it runs. It is
// built on a Collector, which only puts together the frames it is given.
//
// Every raw qS frame travels sealed as frame || CRC-32C(frame), four
// big-endian checksum bytes. OpenFrame verifies the seal before any
// header field is read, because JAB Code's soft-decision correction can
// turn a camera-damaged symbol into a confidently wrong codeword. The
// checksum detects corruption; it does not authenticate the sender.
// qrstream/FORMAT.md specifies everything inside the seal.
//
// A code of docked symbols carries a frame in every symbol, in docking
// order, with zero bytes between a frame and the next symbol. Only the
// first names the stream; the docked ones leave out what follows from
// it. A caller passes the content of a code it read whole like that of a
// single symbol, and of a code it read in part the content of the symbols
// it has, joined in docking order. Those of a code whose first symbol did
// not read count for a Receiver, or once a Sequence completed them.
package receive

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"iter"

	"github.com/srlehn/serve/internal/barcodestream"
)

const (
	// SealLen is the size of the envelope checksum appended to every
	// raw qS frame.
	SealLen = 4
	// minSealedLen is the smallest well-formed sealed frame: the qS
	// header, one part, and the checksum.
	minSealedLen = headerLen + barcodestream.PartLen + SealLen
	headerLen    = 14

	// A docked frame starts with two bytes: this bit, which neither the
	// magic nor the zero bytes between symbols have, and how many parts
	// after the code's first one its own start.
	docked          = 1 << 15
	dockedHeaderLen = 2
	minDockedLen    = dockedHeaderLen + barcodestream.PartLen + SealLen
	// MaxDockedOffset is the last part a docked frame can start at,
	// counted from the code's first.
	MaxDockedOffset = docked - 1

	// maxStarts bounds the work on content made to look like the start
	// of a frame everywhere. A code has at most 61 symbols.
	maxStarts = 256
	// maxMissing is how many parts of symbols that are not in the content
	// may lie between a damaged symbol and the next frame. More would let
	// more of the damaged bytes pass for a start.
	maxMissing = 1024
)

var magic = []byte(`qS`)

var crcTable = crc32.MakeTable(crc32.Castagnoli)

var (
	ErrFrameTooShort = errors.New(`receive: sealed frame is shorter than 26 bytes`)
	ErrFrameChecksum = errors.New(`receive: frame checksum mismatch`)
)

// Framed reports whether the content of a code starts like a frame. Any
// other content of a code that was read whole is that of an ordinary
// JAB Code, which has nothing to do with a stream.
func Framed(content []byte) bool {
	return bytes.HasPrefix(content, magic)
}

// Seal appends CRC-32C(frame) to a raw qS frame as four big-endian
// bytes; senders use it, and OpenFrame reverses it.
func Seal(frame []byte) []byte {
	return binary.BigEndian.AppendUint32(frame, crc32.Checksum(frame, crcTable))
}

// SealDocked seals a raw qS frame for a docked symbol of a code whose
// first part is offset parts before the frame's, at most
// MaxDockedOffset. The checksum is that of the whole frame, so it also
// covers what is left out: next to another stream's first frame it does
// not verify.
func SealDocked(frame []byte, offset int) []byte {
	out := make([]byte, dockedHeaderLen, len(frame)-headerLen+dockedHeaderLen+SealLen)
	binary.BigEndian.PutUint16(out, docked|uint16(offset))
	out = append(out, frame[headerLen:]...)
	return binary.BigEndian.AppendUint32(out, crc32.Checksum(frame, crcTable))
}

// DockedParts returns how many parts a docked symbol of this byte
// capacity holds, 0 if it is too small for any.
func DockedParts(capacity int) int {
	return max(capacity-dockedHeaderLen-SealLen, 0) / barcodestream.PartLen
}

// OpenFrame verifies a sealed frame's checksum and returns the raw qS
// frame inside, which aliases sealed; of a code of docked symbols it
// returns the first frame that verifies. Receivers call it, directly or
// through FrameID and Collector.AddBytes, so that a corrupted symbol
// decode never reaches header parsing or collection.
func OpenFrame(sealed []byte) ([]byte, error) {
	if len(sealed) < minSealedLen {
		return nil, ErrFrameTooShort
	}
	for f := range walk(sealed, nil) {
		return f.raw, nil
	}
	return nil, ErrFrameChecksum
}

// frame is one that verified in the content of a code.
type frame struct {
	raw       []byte // with the header, which a docked one leaves out
	offset    int    // of its first part from that of its code
	completed bool   // with a header that is not from this content
}

// walk yields the frames that verify in the content of a code. With a sequence
// they include docked ones of the codes near the last one it knows. A code is
// of one stream, that of its first frame, and frames of others are passed over.
func walk(content []byte, sequence *Sequence) iter.Seq[frame] {
	return func(yield func(frame) bool) {
		if n := len(content) - SealLen; n > 0 && sealedBy(content[:n], content[n:]) {
			yield(frame{raw: content[:n]})
			return
		}
		var stream []byte // the first frame that verified
		var first []byte  // the last frame with a header of its own
		next := 0         // where its code goes on, in parts from first's
		lost := 0         // bytes passed over since a frame verified
		for starts := 0; starts < maxStarts && len(content) >= minDockedLen; {
			var f frame
			size := 0
			offset := int(binary.BigEndian.Uint16(content))
			switch {
			case bytes.HasPrefix(content, magic) && len(content) >= minSealedLen:
				starts++
				offset = 0
				if n := partsLen(content[headerLen:], content[:headerLen], lost > 0); n > 0 {
					f.raw, size = content[:headerLen+n], headerLen+n+SealLen
				}
			case offset&docked != 0:
				offset &^= docked
				if offset < next {
					break
				}
				// Between two frames that verify, symbols may be missing.
				// After a damaged one, the parts it held and a few missing
				// symbols must explain the offset, or most of its bytes
				// would pass for a start. A sequence knows the offsets that
				// there are.
				near := first != nil && (lost == 0 || offset <= next+lost/barcodestream.PartLen+maxMissing)
				known := sequence != nil && sequence.parts[offset] > 0
				if !near && !known {
					break
				}
				starts++
				var header []byte
				n := 0
				if near {
					header = barcodestream.HeaderAfter(first, offset)
					n = partsLen(content[dockedHeaderLen:], header, lost > 0)
				}
				if n == 0 && known {
					header, n = sequence.header(offset, content[dockedHeaderLen:])
					f.completed = true
				}
				if n > 0 {
					f.raw, size = append(header, content[dockedHeaderLen:dockedHeaderLen+n]...), dockedHeaderLen+n+SealLen
				}
			}
			if f.raw == nil {
				// a damaged frame, or zero bytes before the next symbol
				if lost > 0 || content[0] != 0 {
					lost++
				}
				content = content[1:]
				continue
			}
			if stream == nil {
				stream = f.raw
			} else if !barcodestream.SameStream(stream, f.raw) {
				content = content[size:]
				continue
			}
			if offset == 0 {
				first = f.raw
			}
			f.offset = offset
			if !yield(f) {
				return
			}
			next, lost = offset+barcodestream.FrameParts(f.raw), 0
			content = content[size:]
		}
	}
}

func sealedBy(frame, seal []byte) bool {
	return binary.BigEndian.Uint32(seal) == crc32.Checksum(frame, crcTable)
}

// partsLen returns the length of the parts that content starts with, or
// 0. A frame does not say how long it is: it ends at the part after
// which the checksum of its header and parts stands. Where the start is
// a guess, inside damaged content, the next frame or the end must follow
// as well, so that chance does not pass for a frame.
func partsLen(content, header []byte, guess bool) int {
	sum := crc32.Checksum(header, crcTable)
	for end := barcodestream.PartLen; end+SealLen <= len(content); end += barcodestream.PartLen {
		sum = crc32.Update(sum, crcTable, content[end-barcodestream.PartLen:end])
		if binary.BigEndian.Uint32(content[end:]) != sum {
			continue
		}
		rest := bytes.TrimLeft(content[end+SealLen:], "\x00")
		if !guess || len(rest) == 0 || bytes.HasPrefix(rest, magic) || rest[0]&(docked>>8) != 0 {
			return end
		}
	}
	return 0
}

// FrameID returns the stream fileID in a sealed frame's header without
// collecting it, so a receiver can skip a frame whose stream it has
// already finished. ok is false if the envelope checksum or the frame
// header is invalid.
func FrameID(sealed []byte) (fileID uint32, ok bool) {
	frame, err := OpenFrame(sealed)
	if err != nil {
		return 0, false
	}
	return barcodestream.FrameID(frame)
}

// FrameTest tells whether a sealed frame is of a test run, whose file is worth
// nothing, so that a receiver of files can pass over it.
func FrameTest(sealed []byte) bool {
	frame, err := OpenFrame(sealed)
	return err == nil && barcodestream.FrameTest(frame)
}

// Parts are the parts of the stream that one frame carries: Count of
// them, which follow one another from First on.
type Parts struct {
	First uint32
	Count int
}

// FrameParts returns the parts in every frame of the content of a code,
// so that a receiver that read a code in part can log which of its
// symbols it has, and tell how much of what it read is new.
func FrameParts(content []byte) []Parts {
	var parts []Parts
	for f := range walk(content, nil) {
		if first, ok := barcodestream.FrameSeq(f.raw); ok {
			parts = append(parts, Parts{First: first, Count: barcodestream.FrameParts(f.raw)})
		}
	}
	return parts
}

// FrameSeq returns the index of a sealed frame's first part, which
// names the code within its stream whatever the sender's symbol plan;
// of a code of docked symbols it is the first frame's. With it a
// receiver can log which code of the sender it has read. ok is false if
// the envelope checksum or the frame header is invalid.
func FrameSeq(sealed []byte) (part uint32, ok bool) {
	frame, err := OpenFrame(sealed)
	if err != nil {
		return 0, false
	}
	return barcodestream.FrameSeq(frame)
}
