package barcodestream

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"iter"
	"math"

	"github.com/klauspost/compress/zstd"
)

type encodeOptions struct {
	fountain   bool
	redundancy float64
	earlyName  bool
	test       bool
}

// Option configures stream framing.
type Option func(*encodeOptions) error

// WithFountain selects fountain coding and sets the coded parts in one
// loop as a multiple of the message's part count. A live stream passes
// a redundancy so large that the loop does not end.
func WithFountain(redundancy float64) Option {
	return func(options *encodeOptions) error {
		if redundancy < 1 || math.IsNaN(redundancy) {
			return fmt.Errorf("qrstream: redundancy must be at least 1, got %g", redundancy)
		}
		options.fountain = true
		options.redundancy = redundancy
		return nil
	}
}

// WithEarlyName lets a receiver show the file's name and size before it
// holds the file, for one part in 512. It does nothing in sequential mode,
// where a receiver needs every part, nor for a name over 255 bytes. The
// other parts stay what they are without it, so a sender may change it
// within a transfer.
func WithEarlyName() Option {
	return func(options *encodeOptions) error {
		options.earlyName = true
		return nil
	}
}

// WithTest marks the stream as one of a test run, so that no receiver of files
// takes it for a transfer.
func WithTest() Option {
	return func(options *encodeOptions) error {
		options.test = true
		return nil
	}
}

// Stream is an encoded file: its message split into parts, and in
// fountain mode the source blocks to code parts from. Framing for a
// symbol of a given capacity comes after, so streams for different
// symbol plans of one file send parts of the same message.
type Stream struct {
	fileID uint32
	flags  byte
	k      int    // parts of the message
	loop   uint64 // parts in one loop
	msg    []byte // sequential mode: the message, k parts

	// fountain mode
	blocks []sourceBlock
	info   [][PartLen]byte // the pieces of the name, with flagInfo
	named  [][PartLen]byte // the same whether they are sent or not
}

type sourceBlock struct {
	code  *code
	inter []byte // intermediate parts
}

// Encode prepares name and data as a stream. The filename is stored
// inside the compressed container.
func Encode(name string, data []byte, options ...Option) (*Stream, error) {
	var config encodeOptions
	for _, option := range options {
		if option == nil {
			return nil, fmt.Errorf("qrstream: nil stream option")
		}
		if err := option(&config); err != nil {
			return nil, err
		}
	}

	// container: uvarint(len(name)) | name | data
	container := make([]byte, 0, binary.MaxVarintLen64+len(name)+len(data))
	container = binary.AppendUvarint(container, uint64(len(name)))
	container = append(container, name...)
	container = append(container, data...)

	// a zstd file, as a folder's archive is, gains nothing from a second
	// pass
	payload, flags := container, byte(flagStore)
	if !bytes.HasPrefix(data, zstdMagic) {
		compressed, err := compress(container)
		if err != nil {
			return nil, err
		}
		if len(compressed) < len(container) {
			payload, flags = compressed, 0
		}
	}

	// the message carries the payload's length because its padding to
	// whole parts is not recoverable from the part count
	msg := binary.AppendUvarint(nil, uint64(len(payload)))
	msg = append(msg, payload...)
	k := (len(msg) + PartLen - 1) / PartLen
	if !receivable(k, len(container), config.fountain) {
		return nil, fmt.Errorf("qrstream: a %d-byte file exceeds what a receiver takes by default", len(data))
	}
	msg = append(msg, make([]byte, k*PartLen-len(msg))...)
	if config.test {
		flags |= flagTest
	}
	s := &Stream{fileID: crc32.Checksum(payload, crcTable), flags: flags, k: k, loop: uint64(k)}
	if !config.fountain {
		s.msg = msg
		return s, nil
	}
	s.flags |= flagFountain
	s.named = infoPieces(name, len(data))
	s.loop = uint64(min(math.Ceil(float64(k)*config.redundancy), 1<<32))
	z := blocks(k)
	s.blocks = make([]sourceBlock, z)
	for i := range z {
		lo, hi := blockRange(k, z, i)
		c := newCode(hi - lo)
		s.blocks[i] = sourceBlock{code: c, inter: c.intermediate(msg[lo*PartLen:hi*PartLen], PartLen)}
	}
	return s.EarlyName(config.earlyName)
}

// EarlyName returns the stream of the same coded message with what
// WithEarlyName adds, or without it.
func (s *Stream) EarlyName(early bool) (*Stream, error) {
	if s.flags&flagFountain == 0 {
		return s, nil
	}
	next := *s
	next.info, next.flags = nil, s.flags&^flagInfo
	if early && s.named != nil {
		next.info, next.flags = s.named, next.flags|flagInfo
	}
	// the name takes the place of coded parts, which a short loop may need
	if next.loop < 1<<32 {
		if err := next.fitLoop(); err != nil {
			return nil, err
		}
	}
	return &next, nil
}

// zstdMagic starts every zstd frame (RFC 8878).
var zstdMagic = []byte{0x28, 0xb5, 0x2f, 0xfd}

// compress returns data as one zstd frame at the highest level: the
// optical link is so much slower than any level that the smallest
// message also arrives first.
func compress(data []byte) ([]byte, error) {
	// concurrency 1 keeps the output deterministic; the fileID is the
	// integrity check, so the zstd frame CRC stays off
	w, err := zstd.NewWriter(nil,
		zstd.WithEncoderLevel(zstd.SpeedBestCompression),
		zstd.WithWindowSize(maxZstdWindow),
		zstd.WithEncoderCRC(false),
		zstd.WithEncoderConcurrency(1))
	if err != nil {
		return nil, err
	}
	defer w.Close()
	return w.EncodeAll(data, nil), nil
}

// receivable reports whether a receiver with the default limits takes a
// stream of k parts and a container of n bytes: a sender must not start
// a transfer that one refuses part way or cannot decompress.
func receivable(k, n int, fountain bool) bool {
	return k <= maxParts && int64(k)*PartLen <= defaultMaxPayloadBytes &&
		collectCost(k, fountain) <= defaultMaxCollectedBytes && int64(n) <= defaultMaxDecodedBytes
}

// fitLoop extends a finite loop until its parts solve every source
// block, so that a receiver holding all of them, as from a whole
// recording, always rebuilds the file: K coded parts of a block need
// not determine it. A loop solves if its first parts do, so a long one
// is checked by a prefix.
func (s *Stream) fitLoop() error {
	limit := 2*uint64(s.k) + 1024
	for n := min(s.loop, limit); ; n = min(n+uint64(s.k/1024+len(s.blocks)), limit) {
		if s.solves(n) {
			s.loop = max(s.loop, n)
			return nil
		}
		if n == limit {
			return fmt.Errorf("qrstream: no loop of %d parts or fewer rebuilds the file", limit)
		}
	}
}

// solves reports whether the first n coded parts rebuild the file.
func (s *Stream) solves(n uint64) bool {
	zero := make([]byte, PartLen)
	index := make([][]uint32, len(s.blocks))
	for part := range n {
		if s.info != nil && isInfoPart(part) {
			continue
		}
		b, e := partBlock(part, len(s.blocks))
		index[b] = append(index[b], e)
	}
	for b, block := range s.blocks {
		// whether a block solves depends on the indices alone
		data := make([][]byte, len(index[b]))
		for i := range data {
			data[i] = zero
		}
		if _, solved := block.code.decode(PartLen, uint64(b), index[b], data); !solved {
			return false
		}
	}
	return true
}

// FirstParts returns the fewest parts, from the first on, that rebuild
// the file, or ok false if limit parts do not: a symbol that holds them
// completes the file alone.
func (s *Stream) FirstParts(limit int) (n int, ok bool) {
	if s.flags&flagFountain == 0 {
		return s.k, s.k <= limit
	}
	for n := s.k; n <= limit; n++ {
		if s.solves(uint64(n)) {
			return n, true
		}
	}
	return 0, false
}

// FileID identifies this stream; the decoder uses it to group frames
// and to verify the reassembled payload.
func (s *Stream) FileID() uint32 { return s.fileID }

// Parts returns the message's part count.
func (s *Stream) Parts() int { return s.k }

// LoopParts returns the parts in one loop: the message's in sequential
// mode, the coded parts the redundancy asks for in fountain mode.
func (s *Stream) LoopParts() uint64 { return s.loop }

// PartsPerFrame returns how many parts a symbol of this byte capacity
// carries, or an error if it carries none.
func PartsPerFrame(capacity int) (int, error) {
	n := (capacity - headerLen) / PartLen
	if n < 1 {
		return 0, fmt.Errorf("qrstream: frame capacity %d is too small for one part", capacity)
	}
	return n, nil
}

// NumFrames returns the frames of one loop for a symbol of this byte
// capacity.
func (s *Stream) NumFrames(capacity int) (int, error) {
	per, err := PartsPerFrame(capacity)
	if err != nil {
		return 0, err
	}
	return int((s.loop + uint64(per) - 1) / uint64(per)), nil
}

// Frames yields the raw frames of one loop for a symbol of this byte
// capacity, each with the index of its first part, starting at the
// part first, taken modulo the loop, and wrapping round to the parts
// before it. A frame ends at the end of the loop, so the last one may
// be shorter. Every yielded slice is freshly allocated. A restarted
// sender, for this or another symbol plan, can so go on with parts a
// receiver has not seen yet.
func (s *Stream) Frames(capacity int, first uint64) iter.Seq2[uint64, []byte] {
	return func(yield func(uint64, []byte) bool) {
		per, err := PartsPerFrame(capacity)
		if err != nil || s.loop == 0 {
			return
		}
		part := first % s.loop
		for sent := uint64(0); sent < s.loop; {
			n := min(uint64(per), s.loop-part, s.loop-sent)
			if !yield(part, s.Frame(part, int(n))) {
				return
			}
			sent += n
			part = (part + n) % s.loop
		}
	}
}

// Frame builds the raw frame of the n parts from first on, which must
// lie within the loop.
func (s *Stream) Frame(first uint64, n int) []byte {
	raw := make([]byte, headerLen+n*PartLen)
	header{flags: s.flags, fileID: s.fileID, part: uint32(first), k: s.k}.marshal(raw)
	parts := raw[headerLen:]
	if s.flags&flagFountain == 0 {
		copy(parts, s.msg[first*PartLen:])
		return raw
	}
	for i := range n {
		part, dst := first+uint64(i), parts[i*PartLen:(i+1)*PartLen]
		if s.info != nil && isInfoPart(part) {
			// in the rotated order of the blocks, for the same reason
			piece, _ := partBlock(part/infoStride, len(s.info))
			copy(dst, s.info[piece][:])
			continue
		}
		z, e := partBlock(part, len(s.blocks))
		b := s.blocks[z]
		b.code.part(b.inter, PartLen, z, e, dst)
	}
	return raw
}

// blocks returns the source blocks of a message of k parts.
func blocks(k int) int {
	return (k + maxBlockParts - 1) / maxBlockParts
}

// blockRange returns the message parts [lo, hi) of source block i of
// z. The blocks split the parts evenly.
func blockRange(k, z, i int) (lo, hi int) {
	at := func(i int) int { return int(int64(k) * int64(i) / int64(z)) }
	return at(i), at(i + 1)
}

// partBlock returns the source block of stream part n among z blocks
// and the part's index within the block. Run r, the parts rz to
// (r+1)z-1, holds coded part r of every block, so that a frame of many
// parts feeds every block alike. Each run is rotated by a hash of r: a
// receiver reading symbols at a steady interval sees parts at a steady
// stride, which a fixed order would map to some blocks only when frames
// carry fewer parts than there are blocks.
func partBlock(n uint64, z int) (block uint64, e uint32) {
	zz := uint64(z)
	r := n / zz
	state := r
	return (n%zz + splitMix64(&state)%zz) % zz, uint32(r)
}

// streamPart is the inverse of partBlock: the stream part that is part e
// of a block among z.
func streamPart(block uint64, e uint32, z int) uint64 {
	zz, r := uint64(z), uint64(e)
	state := r
	return r*zz + (block+zz-splitMix64(&state)%zz)%zz
}
