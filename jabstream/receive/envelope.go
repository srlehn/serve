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
package receive

import (
	"encoding/binary"
	"errors"
	"hash/crc32"

	"github.com/srlehn/serve/internal/barcodestream"
)

const (
	// SealLen is the size of the envelope checksum appended to every
	// raw qS frame.
	SealLen = 4
	// minSealedLen is the smallest well-formed sealed frame: the qS
	// header, one payload byte, and the checksum.
	minSealedLen = 11 + 1 + SealLen
)

var crcTable = crc32.MakeTable(crc32.Castagnoli)

var (
	ErrFrameTooShort = errors.New(`receive: sealed frame is shorter than 16 bytes`)
	ErrFrameChecksum = errors.New(`receive: frame checksum mismatch`)
)

// Seal appends CRC-32C(frame) to a raw qS frame as four big-endian
// bytes; senders use it, and OpenFrame reverses it.
func Seal(frame []byte) []byte {
	return binary.BigEndian.AppendUint32(frame, crc32.Checksum(frame, crcTable))
}

// OpenFrame verifies a sealed frame's checksum and returns the raw qS
// frame inside, which aliases sealed. Receivers call it, directly or
// through FrameID and Collector.AddBytes, so that a corrupted symbol
// decode never reaches header parsing or collection.
func OpenFrame(sealed []byte) ([]byte, error) {
	if len(sealed) < minSealedLen {
		return nil, ErrFrameTooShort
	}
	frame := sealed[:len(sealed)-SealLen]
	if binary.BigEndian.Uint32(sealed[len(frame):]) != crc32.Checksum(frame, crcTable) {
		return nil, ErrFrameChecksum
	}
	return frame, nil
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

// FrameSeq returns the number in a sealed frame's header, which names
// the symbol within its stream: the seed of the code in a fountain
// stream, the index in a sequential one. With it a receiver can log
// which symbol of the sender it has read. ok is false if the envelope
// checksum or the frame header is invalid.
func FrameSeq(sealed []byte) (seq uint16, ok bool) {
	frame, err := OpenFrame(sealed)
	if err != nil {
		return 0, false
	}
	return barcodestream.FrameSeq(frame)
}
