package barcodestream

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math/bits"
	"slices"
	"sync"

	"github.com/klauspost/compress/zstd"
)

const (
	defaultMaxCollectedBytes = 128 << 20
	defaultMaxPayloadBytes   = 128 << 20
	defaultMaxDecodedBytes   = 128 << 20
	defaultMaxStreams        = 16

	// codedPartCost is what a held coded part costs: its bytes and its
	// index in its block.
	codedPartCost = PartLen + partIndexCost
	partIndexCost = 4
)

// collectCost returns what the collector reserves for a stream of k
// parts: in sequential mode the message and its bitset; in fountain
// mode a coded part with its index for each part, and room for the few
// parts beyond its size a source block may take to solve. Encode
// refuses a stream that costs more than the default limits, so a
// receiver with those takes every stream a sender starts.
func collectCost(k int, fountain bool) int64 {
	if !fountain {
		return int64(k)*PartLen + 8*int64((k+63)/64)
	}
	return int64(k+k/16+64*blocks(k)) * codedPartCost
}

// Limits bounds what a Collector holds. A field that is zero or
// negative selects its default.
type Limits struct {
	// CollectedBytes bounds the parts held across all streams in
	// progress, with what holding them costs; default 128 MiB.
	CollectedBytes int64
	// PayloadBytes bounds one stream's assembled message, the possibly
	// compressed container; default 128 MiB.
	PayloadBytes int64
	// DecodedBytes bounds one stream's decompressed container, name and
	// file data together; default 128 MiB.
	DecodedBytes int64
	// Streams bounds the streams in progress at once; default 16.
	Streams int
	// Tests takes the frames of test runs too, whose files are worth
	// nothing. Without it they are ErrTest.
	Tests bool
}

func (l Limits) withDefaults() Limits {
	if l.CollectedBytes <= 0 {
		l.CollectedBytes = defaultMaxCollectedBytes
	}
	if l.PayloadBytes <= 0 {
		l.PayloadBytes = defaultMaxPayloadBytes
	}
	if l.DecodedBytes <= 0 {
		l.DecodedBytes = defaultMaxDecodedBytes
	}
	if l.Streams <= 0 {
		l.Streams = defaultMaxStreams
	}
	return l
}

// ErrNoRoom is the error for a frame that a collector has no room for beside
// the other streams it holds, but would have without them.
var ErrNoRoom = errors.New("qrstream: no room beside the other streams")

// Progress reports collection state after a frame was added: Have of
// the message's Total parts are held, or in fountain mode as many
// coded parts, counted up to each source block's size. New counts the
// parts of the frame that were not held and still help, without those
// that bring Name and Size.
type Progress struct {
	FileID uint32
	Have   int
	Total  int
	New    int
	Done   bool
	// Restarted tells that the parts held before this frame were dropped, as
	// the sender now sends the file the other way.
	Restarted bool

	// Name and Size are the file's, empty and 0 until the stream has given
	// them. A sender may leave them out, and then only the file itself
	// brings its name. They are for showing: what the file is verified
	// against covers the name that comes with it, not this one.
	Name string
	Size int64
}

// Collector reassembles a file from frames supplied in any order and of
// any symbol plan, with duplicates (as a repeating loop and a camera
// reading one symbol several times produce) being free. It is
// barcode-agnostic and safe for concurrent use.
type Collector struct {
	mu             sync.Mutex
	streams        map[uint32]*partial
	collectedBytes int64
	limits         Limits
}

type partial struct {
	flags byte
	k     int   // parts of the message
	bytes int64 // reserved against Limits.CollectedBytes

	// sequential mode
	msg  []byte
	held []uint64 // bitset of the parts held
	have int

	// fountain mode
	used   int64         // what the held parts cost, within bytes while they fit
	recent [32]frameSpan // the last frames taken, to skip a symbol read again
	slot   int           // where recent takes the next frame
	blocks []*collectBlock
	solved int
	info   fileInfo
}

func (p *partial) progress(fileID uint32, added int) Progress {
	have, done := p.have, p.have == p.k
	if p.flags&flagFountain != 0 {
		have, done = 0, p.solved == len(p.blocks)
		for _, b := range p.blocks {
			if b.out != nil {
				have += b.k
			} else {
				have += min(len(b.index), b.k)
			}
		}
	}
	return Progress{FileID: fileID, Have: have, Total: p.k, New: added, Done: done, Name: p.info.name, Size: p.info.size}
}

// frameSpan names a frame by its parts: a sender of any symbol plan
// sends each span of parts once per loop. With the early name some of
// them are others than without.
type frameSpan struct {
	part, parts uint32
	info        bool
}

// collectBlock holds the coded parts of one source block until they
// solve it.
type collectBlock struct {
	z     uint64 // the block's index
	k     int
	index []uint32 // in-block index of each part held, or that solved it
	parts []byte
	out   []byte // the block's message parts once solved
	next  int    // parts held at which to try solving next
	tried int    // parts held at the last try
}

// NewCollector returns a collector bounded by limits. Call Forget after
// consuming a stream to release its share of the collector's limits.
func NewCollector(limits Limits) *Collector {
	return &Collector{
		streams: make(map[uint32]*partial),
		limits:  limits.withDefaults(),
	}
}

// AddBytes registers a frame from its raw symbol content. With an error for
// a frame that parses, the progress tells at least its stream and Total.
func (c *Collector) AddBytes(raw []byte) (Progress, error) {
	h, parts, err := parseFrame(raw)
	if err != nil {
		return Progress{}, err
	}
	if h.flags&flagTest != 0 && !c.limits.Tests {
		return Progress{FileID: h.fileID, Total: h.k}, ErrTest
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	p, restarted := c.streams[h.fileID], false
	progress := func(added int) Progress {
		progress := p.progress(h.fileID, added)
		progress.Restarted = restarted
		return progress
	}
	if p == nil {
		if p, err = c.open(h); err != nil {
			return Progress{FileID: h.fileID, Total: h.k}, err
		}
	} else if p.k == h.k && (p.flags^h.flags)&^flagInfo == flagFountain {
		// The sender now sends the file the other way, or another one does.
		// Their parts do not go together, and those held would block the
		// file for good. They stay only if there is no room for the new.
		delete(c.streams, h.fileID)
		c.collectedBytes -= p.bytes
		held := p
		if p, err = c.open(h); err != nil {
			c.streams[h.fileID] = held
			c.collectedBytes += held.bytes
			return held.progress(h.fileID, 0), err
		}
		restarted = true
	} else if p.k != h.k || (p.flags^h.flags)&^flagInfo != 0 {
		return p.progress(h.fileID, 0), fmt.Errorf("qrstream: frame of %d parts inconsistent with stream %08x", h.k, h.fileID)
	}
	n, added := len(parts)/PartLen, 0
	if p.flags&flagFountain == 0 {
		for i := range n {
			j := int(h.part) + i
			if p.held[j/64]&(1<<(j%64)) != 0 {
				continue
			}
			p.held[j/64] |= 1 << (j % 64)
			copy(p.msg[j*PartLen:], parts[i*PartLen:(i+1)*PartLen])
			p.have++
			added++
		}
		return progress(added), nil
	}
	// a camera reads each symbol several times in a row, which recent
	// skips without going through the parts held
	span := frameSpan{h.part, uint32(n), h.flags&flagInfo != 0}
	if p.solved < len(p.blocks) && !slices.Contains(p.recent[:], span) {
		p.recent[p.slot] = span
		p.slot = (p.slot + 1) % len(p.recent)
		repeated := p.repeated(uint64(h.part), n)
		for i := range n {
			part := uint64(h.part) + uint64(i)
			if h.flags&flagInfo != 0 && isInfoPart(part) {
				p.info.add(parts[i*PartLen : (i+1)*PartLen])
				continue
			}
			z, e := partBlock(part, len(p.blocks))
			b := p.blocks[z]
			if b.out != nil || repeated[i] {
				continue
			}
			if err := c.hold(p, codedPartCost); err != nil {
				// the rest of the frame may be given again
				p.recent = [len(p.recent)]frameSpan{}
				return progress(added), err
			}
			added++
			b.index = append(b.index, e)
			b.parts = append(b.parts, parts[i*PartLen:(i+1)*PartLen]...)
			if len(b.index) >= b.next {
				c.solve(p, b)
			}
		}
		// no other frame may follow, if the sender shows a single code
		c.settle(p)
	}
	return progress(added), nil
}

// open starts collecting the stream of a first frame, if the limits
// leave room for what it will hold at the least.
func (c *Collector) open(h header) (*partial, error) {
	if int64(h.k)*PartLen > c.limits.PayloadBytes {
		return nil, fmt.Errorf("qrstream: stream %08x of %d parts exceeds the %d-byte payload limit", h.fileID, h.k, c.limits.PayloadBytes)
	}
	p := &partial{flags: h.flags &^ flagInfo, k: h.k}
	cost := collectCost(h.k, h.flags&flagFountain != 0)
	if len(c.streams) >= c.limits.Streams && cost <= c.limits.CollectedBytes {
		return nil, fmt.Errorf("%w: %d are the limit", ErrNoRoom, c.limits.Streams)
	}
	// reserving the whole stream up front keeps a later stream from
	// taking the room this one still needs
	if err := c.reserve(p, cost); err != nil {
		return nil, fmt.Errorf("stream %08x of %d parts: %w", h.fileID, h.k, err)
	}
	if h.flags&flagFountain != 0 {
		z := blocks(h.k)
		p.blocks = make([]*collectBlock, z)
		for i := range z {
			lo, hi := blockRange(h.k, z, i)
			p.blocks[i] = &collectBlock{z: uint64(i), k: hi - lo, next: hi - lo}
		}
	} else {
		p.held = make([]uint64, (h.k+63)/64)
		p.msg = make([]byte, h.k*PartLen)
	}
	c.streams[h.fileID] = p
	return p, nil
}

// solve tries to decode block b from the parts it holds. Short of
// enough independent parts it waits for a few more before the next try,
// so that the tries stay a small multiple of one decode.
func (c *Collector) solve(p *partial, b *collectBlock) {
	b.tried = len(b.index)
	b.sort()
	parts := make([][]byte, len(b.index))
	for i := range parts {
		parts[i] = b.parts[i*PartLen : (i+1)*PartLen]
	}
	out, ok := newCode(b.k).decode(PartLen, b.z, b.index, parts)
	if !ok {
		b.next = len(b.index) + b.k/1024 + 1
		return
	}
	p.used += int64(len(out)) - int64(len(b.parts))
	b.out, b.parts = out, nil
	if p.solved++; p.solved == len(p.blocks) {
		// only Frames of an unfinished stream needs the indices
		for _, b := range p.blocks {
			p.used -= int64(len(b.index)) * partIndexCost
			b.index = nil
		}
		c.collectedBytes -= p.bytes - p.used
		p.bytes = p.used
	}
}

// repeated tells which of the n stream parts from first on unsolved
// blocks hold already, as from the sender's last loop, from a frame of
// another symbol plan, or from before a restart. Taken twice they would
// count twice in the progress, which would fall back later.
func (p *partial) repeated(first uint64, n int) []bool {
	z := len(p.blocks)
	lo, hi := uint32(first/uint64(z)), uint32((first+uint64(n)-1)/uint64(z))
	repeated := make([]bool, n)
	for _, b := range p.blocks {
		if b.out != nil {
			continue
		}
		for _, e := range b.index {
			if e < lo || e > hi {
				continue
			}
			// below first the difference wraps to more than n
			if i := streamPart(b.z, e, z) - first; i < uint64(n) {
				repeated[i] = true
			}
		}
	}
	return repeated
}

// sort puts the parts b holds in the order of their index.
func (b *collectBlock) sort() {
	if slices.IsSorted(b.index) {
		return
	}
	order := make([]int, len(b.index))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(x, y int) int { return cmp.Compare(b.index[x], b.index[y]) })
	index := make([]uint32, 0, len(order))
	parts := make([]byte, 0, len(b.parts))
	for _, i := range order {
		index = append(index, b.index[i])
		parts = append(parts, b.parts[i*PartLen:(i+1)*PartLen]...)
	}
	b.index, b.parts = index, parts
}

func (c *Collector) reserve(p *partial, n int64) error {
	if n > c.limits.CollectedBytes-p.bytes {
		return fmt.Errorf("qrstream: collected parts exceed the %d-byte limit", c.limits.CollectedBytes)
	}
	if n > c.limits.CollectedBytes-c.collectedBytes {
		return fmt.Errorf("%w: %d bytes are the limit", ErrNoRoom, c.limits.CollectedBytes)
	}
	p.bytes += n
	c.collectedBytes += n
	return nil
}

// hold counts n more bytes held by the fountain stream p, from its
// reservation while that lasts.
func (c *Collector) hold(p *partial, n int64) error {
	if over := p.used + n - p.bytes; over > 0 {
		if err := c.reserve(p, over); err != nil {
			return err
		}
	}
	p.used += n
	return nil
}

// Missing lists the part indices still needed for the given stream.
// For a fountain stream it returns nil: no specific part is missing,
// any fresh coded parts help.
func (c *Collector) Missing(fileID uint32) []int {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.streams[fileID]
	if p == nil || p.flags&flagFountain != 0 {
		return nil
	}
	var out []int
	for w, held := range p.held {
		for missing := ^held; missing != 0; missing &= missing - 1 {
			if j := w*64 + bits.TrailingZeros64(missing); j < p.k {
				out = append(out, j)
			}
		}
	}
	return out
}

// Forget drops a stream's collected parts, freeing their memory. A
// long-running receiver calls it after pulling a completed file so
// finished streams do not accumulate; the stream's fileID is enough
// to recognize and skip its later frames without re-collecting.
func (c *Collector) Forget(fileID uint32) {
	c.mu.Lock()
	if p := c.streams[fileID]; p != nil {
		c.collectedBytes -= p.bytes
	}
	delete(c.streams, fileID)
	c.mu.Unlock()
}

// Done reports whether any stream is complete.
func (c *Collector) Done() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id := range c.streams {
		if c.complete(id) != nil {
			return true
		}
	}
	return false
}

func (c *Collector) complete(fileID uint32) *partial {
	p := c.streams[fileID]
	switch {
	case p == nil:
		return nil
	case p.flags&flagFountain != 0 && p.solved == len(p.blocks):
		return p
	case p.flags&flagFountain == 0 && p.have == p.k:
		return p
	}
	return nil
}

// File returns the first completely collected file, verifying the
// payload against its fileID and restoring the original name.
func (c *Collector) File() (name string, data []byte, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, p := range c.streams {
		if c.settle(p); c.complete(id) != nil {
			return c.fileLocked(id)
		}
	}
	return "", nil, errors.New("qrstream: no complete stream collected yet")
}

// settle tries to solve the blocks of a fountain stream that hold
// enough parts but wait for more before their next try, since the end
// of a frame or of a recording may bring no more.
func (c *Collector) settle(p *partial) {
	for _, b := range p.blocks {
		if b.out == nil && len(b.index) >= b.k && len(b.index) > b.tried {
			c.solve(p, b)
		}
	}
}

// FileByID returns a specific completed stream by its fileID. A
// receiver that keeps collecting after the first file completes (a
// camera loop scanning several streams in turn) uses this to fetch
// exactly the stream that just finished, rather than File's
// arbitrary first-complete choice.
func (c *Collector) FileByID(fileID uint32) (name string, data []byte, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if p := c.streams[fileID]; p != nil {
		c.settle(p)
	}
	if c.complete(fileID) == nil {
		return "", nil, fmt.Errorf("qrstream: stream %08x not complete", fileID)
	}
	return c.fileLocked(fileID)
}

// fileLocked reconstructs the completed stream id; caller holds mu.
func (c *Collector) fileLocked(id uint32) (name string, data []byte, err error) {
	p := c.streams[id]
	msg := p.msg
	if p.flags&flagFountain != 0 {
		msg = make([]byte, 0, p.k*PartLen)
		for _, b := range p.blocks {
			msg = append(msg, b.out...)
		}
	}
	plen, n := binary.Uvarint(msg)
	if n <= 0 || uint64(len(msg)-n) < plen {
		return "", nil, fmt.Errorf("qrstream: stream %08x: corrupt message length", id)
	}
	payload := msg[n : n+int(plen)]
	if crc32.Checksum(payload, crcTable) != id {
		return "", nil, fmt.Errorf("qrstream: stream %08x checksum mismatch", id)
	}
	container := payload
	if p.flags&flagStore == 0 {
		r, err := zstd.NewReader(nil,
			zstd.WithDecoderConcurrency(1),
			zstd.WithDecoderLowmem(true),
			zstd.WithDecoderMaxWindow(maxZstdWindow),
			zstd.WithDecoderMaxMemory(uint64(c.limits.DecodedBytes)))
		if err != nil {
			return "", nil, err
		}
		container, err = r.DecodeAll(payload, nil)
		r.Close()
		if err != nil {
			return "", nil, fmt.Errorf("qrstream: stream %08x: %w", id, err)
		}
	}
	nameLen, n := binary.Uvarint(container)
	if n <= 0 || uint64(len(container)-n) < nameLen {
		return "", nil, fmt.Errorf("qrstream: stream %08x: corrupt container", id)
	}
	return string(container[n : n+int(nameLen)]), container[n+int(nameLen):], nil
}
