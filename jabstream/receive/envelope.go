// Package receive is the receiving half of jabstream: it opens sealed
// JAB frames and reassembles the files they carry. Decoding symbol
// images is left to the caller's JAB Code reader, and the package
// imports only the standard library and github.com/klauspost/compress,
// so a native app can embed it beside its own jabcode build without
// serve's encoder, HTTP or image code.
//
// Every raw qS frame travels sealed as frame || CRC-32C(frame), four
// big-endian checksum bytes. OpenFrame verifies the seal before any
// header field is read, because JAB Code's soft-decision correction can
// turn a camera-damaged symbol into a confidently wrong codeword. The
// checksum detects corruption; it does not authenticate the sender.
// qrstream/FORMAT.md specifies everything inside the seal.
//
// A code of docked symbols carries one sealed frame in every symbol, in
// docking order, with zero bytes between a frame and the next symbol. A
// caller passes the content of a code it read whole like that of a
// single symbol, and of a code it read in part the content of the
// symbols it has, one by one or joined.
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
	// maxStarts bounds the work on content made to look like the start
	// of a frame everywhere. A code has at most 61 symbols.
	maxStarts = 256
)

var magic = []byte(`qS`)

var crcTable = crc32.MakeTable(crc32.Castagnoli)

var (
	ErrFrameTooShort = errors.New(`receive: sealed frame is shorter than 26 bytes`)
	ErrFrameChecksum = errors.New(`receive: frame checksum mismatch`)
)

// Seal appends CRC-32C(frame) to a raw qS frame as four big-endian
// bytes; senders use it, and OpenFrame reverses it.
func Seal(frame []byte) []byte {
	return binary.BigEndian.AppendUint32(frame, crc32.Checksum(frame, crcTable))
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
	for frame := range frames(sealed) {
		return frame, nil
	}
	return nil, ErrFrameChecksum
}

// frames yields the raw frames that verify in the content of a code.
func frames(content []byte) iter.Seq[[]byte] {
	return func(yield func([]byte) bool) {
		if n := len(content) - SealLen; n > 0 && sealedBy(content[:n], content[n:]) {
			yield(content[:n])
			return
		}
		for range maxStarts {
			start := bytes.Index(content, magic)
			if start < 0 {
				return
			}
			content = content[start:]
			frame := cutFrame(content)
			if frame == nil {
				// a damaged frame, or the magic inside one
				content = content[len(magic):]
				continue
			}
			if !yield(frame) {
				return
			}
			content = content[len(frame)+SealLen:]
		}
	}
}

func sealedBy(frame, seal []byte) bool {
	return binary.BigEndian.Uint32(seal) == crc32.Checksum(frame, crcTable)
}

// cutFrame returns the frame that content starts with, or nil. The
// frame does not say how long it is: it ends at the part after which
// its checksum stands, followed by nothing but zero bytes up to another
// frame or the end.
func cutFrame(content []byte) []byte {
	if len(content) < minSealedLen {
		return nil
	}
	sum := crc32.Checksum(content[:headerLen], crcTable)
	for end := headerLen + barcodestream.PartLen; end+SealLen <= len(content); end += barcodestream.PartLen {
		sum = crc32.Update(sum, crcTable, content[end-barcodestream.PartLen:end])
		if binary.BigEndian.Uint32(content[end:]) != sum {
			continue
		}
		if rest := bytes.TrimLeft(content[end+SealLen:], "\x00"); len(rest) == 0 || bytes.HasPrefix(rest, magic) {
			return content[:end]
		}
	}
	return nil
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

// FrameSeq returns the index of a sealed frame's first part, which
// names the symbol within its stream whatever the sender's symbol
// plan. With it a receiver can log which symbol of the sender it has
// read. ok is false if the envelope checksum or the frame header is
// invalid.
func FrameSeq(sealed []byte) (part uint32, ok bool) {
	frame, err := OpenFrame(sealed)
	if err != nil {
		return 0, false
	}
	return barcodestream.FrameSeq(frame)
}
