package barcodestream

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
)

// PartLen is the size of every part. A symbol carries as many as it
// holds, so what it cannot use is less than one part, whatever its
// capacity: the parts of a file fit every symbol plan alike.
const PartLen = 8

// Frame layout: [header headerLen bytes][parts of PartLen bytes, as many
// as the symbol holds]. FORMAT.md is normative.
//
//	off len field
//	0   2   magic "qS"
//	2   1   format version (high nibble) | flags (low nibble)
//	3   4   fileID: CRC-32C of the complete (compressed) container
//	7   4   part: index of the frame's first part (big endian)
//	11  3   k: the message's part count (big endian)
const (
	magic0, magic1 = 'q', 'S'
	formatVersion  = 5
	headerLen      = 14
	maxParts       = 1<<24 - 1

	flagFountain = 1 << 0 // fountain mode: parts are coded parts
	flagStore    = 1 << 1 // container stored uncompressed
	flagInfo     = 1 << 2 // some parts give the file's name and size
	flagTest     = 1 << 3 // the file is of a test run and worth nothing

	// maxZstdWindow is the largest zstd window the encoder writes and
	// the collector accepts, so a receiver's decompression memory does
	// not depend on what a sender declares.
	maxZstdWindow = 8 << 20
)

var crcTable = crc32.MakeTable(crc32.Castagnoli)

var (
	ErrNotQRStream = errors.New("qrstream: not a qrstream frame")
	ErrVersion     = errors.New("qrstream: unsupported format version")
	// ErrTest is the error of a Collector without Limits.Tests for a frame of
	// a test run.
	ErrTest = errors.New("qrstream: a frame of a test run")
)

type header struct {
	flags  byte
	fileID uint32
	part   uint32
	k      int
}

func (h header) marshal(dst []byte) {
	dst[0], dst[1] = magic0, magic1
	dst[2] = formatVersion<<4 | h.flags&0x0f
	binary.BigEndian.PutUint32(dst[3:7], h.fileID)
	binary.BigEndian.PutUint32(dst[7:11], h.part)
	dst[11], dst[12], dst[13] = byte(h.k>>16), byte(h.k>>8), byte(h.k)
}

// HeaderAfter returns the header of the frame of the same stream whose
// first part is the given number of parts after that of frame, so that
// a carrier can leave out headers that follow from another frame's.
func HeaderAfter(frame []byte, parts int) []byte {
	raw := bytes.Clone(frame[:headerLen])
	binary.BigEndian.PutUint32(raw[7:11], binary.BigEndian.Uint32(raw[7:11])+uint32(parts))
	return raw
}

// SameStream tells whether the headers of two frames differ in nothing but the
// first part.
func SameStream(a, b []byte) bool {
	return bytes.Equal(a[:7], b[:7]) && bytes.Equal(a[11:headerLen], b[11:headerLen])
}

// FrameID returns the stream fileID in a raw frame's header without
// collecting it, so a receiver can skip a frame whose stream it has
// already finished. ok is false if raw is not a qrstream frame.
func FrameID(raw []byte) (fileID uint32, ok bool) {
	h, _, err := parseFrame(raw)
	if err != nil {
		return 0, false
	}
	return h.fileID, true
}

// FrameSeq returns the index of the frame's first part, which names the
// frame within its stream: a sender never sends one part index twice
// in a loop, whatever its symbol plan. ok is false if raw is not a
// qrstream frame.
func FrameSeq(raw []byte) (part uint32, ok bool) {
	h, _, err := parseFrame(raw)
	if err != nil {
		return 0, false
	}
	return h.part, true
}

// FrameTest tells whether a raw frame is of a test run, so that a receiver of
// files can pass over it.
func FrameTest(raw []byte) bool {
	h, _, err := parseFrame(raw)
	return err == nil && h.flags&flagTest != 0
}

// FrameParts returns how many parts a raw frame of this stream format
// carries.
func FrameParts(raw []byte) int {
	return max(len(raw)-headerLen, 0) / PartLen
}

// parseFrame returns the header and the parts of a frame.
func parseFrame(raw []byte) (header, []byte, error) {
	var h header
	if len(raw) < headerLen || raw[0] != magic0 || raw[1] != magic1 {
		return h, nil, ErrNotQRStream
	}
	if raw[2]>>4 != formatVersion {
		return h, nil, ErrVersion
	}
	h.flags = raw[2] & 0x0f
	h.fileID = binary.BigEndian.Uint32(raw[3:7])
	h.part = binary.BigEndian.Uint32(raw[7:11])
	h.k = int(raw[11])<<16 | int(raw[12])<<8 | int(raw[13])
	parts := raw[headerLen:]
	n := len(parts) / PartLen
	switch {
	case h.flags&(flagInfo|flagFountain) == flagInfo:
		return h, nil, errors.New("qrstream: a sequential stream has no parts to spare for the file's name")
	case h.k == 0:
		return h, nil, errors.New("qrstream: frame names no parts")
	case n == 0 || len(parts)%PartLen != 0:
		return h, nil, fmt.Errorf("qrstream: %d frame bytes after the header are not whole parts", len(parts))
	case h.flags&flagFountain == 0 && uint64(h.part)+uint64(n) > uint64(h.k):
		return h, nil, fmt.Errorf("qrstream: parts %d to %d of %d", h.part, uint64(h.part)+uint64(n)-1, h.k)
	case uint64(h.part)+uint64(n) > 1<<32:
		return h, nil, fmt.Errorf("qrstream: parts %d to %d pass the last part index", h.part, uint64(h.part)+uint64(n)-1)
	}
	return h, parts, nil
}
