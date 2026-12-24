package barcodestream

import (
	"math/bits"
	"slices"
)

// heldFrameParts bounds the frames that Collector.Frames returns, so
// that one damaged in storage costs only a small part of the stream.
const heldFrameParts = 1 << 12

// Frames returns what is held of an unfinished stream as frames that
// AddBytes of another collector takes, so that a receiver can store them
// and go on after a restart. They are not the frames that came in:
// parts read more than once are in them once, and frames that follow one
// another are joined. It returns nil for a stream that is not held or is
// complete, since that one is better kept as its file.
func (c *Collector) Frames(fileID uint32) [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.streams[fileID]
	if p == nil || c.complete(fileID) != nil {
		return nil
	}
	held, part := p.heldParts()
	frames := p.info.frames(header{flags: p.flags, fileID: fileID, k: p.k})
	for len(held) > 0 {
		n := 1
		for n < min(len(held), heldFrameParts) && held[n] == held[0]+uint32(n) {
			n++
		}
		raw := make([]byte, headerLen, headerLen+n*PartLen)
		header{flags: p.flags, fileID: fileID, part: held[0], k: p.k}.marshal(raw)
		for _, i := range held[:n] {
			raw = append(raw, part(i)...)
		}
		frames = append(frames, raw)
		held = held[n:]
	}
	return frames
}

// heldParts returns the stream indices of the parts held, in order and
// each once, and a function that gives the bytes of one of them. The
// parts of a solved block are gone, so they are coded again from it.
func (p *partial) heldParts() (held []uint32, part func(uint32) []byte) {
	if p.flags&flagFountain == 0 {
		for w, set := range p.held {
			for ; set != 0; set &= set - 1 {
				held = append(held, uint32(w*64+bits.TrailingZeros64(set)))
			}
		}
		return held, func(n uint32) []byte { return p.msg[int(n)*PartLen : (int(n)+1)*PartLen] }
	}
	parts := make([][]byte, len(p.blocks))
	for i, b := range p.blocks {
		if b.out == nil {
			b.sort()
			parts[i] = b.parts
		} else {
			code := newCode(b.k)
			inter := code.intermediate(b.out, PartLen)
			parts[i] = make([]byte, len(b.index)*PartLen)
			for j, e := range b.index {
				code.part(inter, PartLen, b.z, e, parts[i][j*PartLen:(j+1)*PartLen])
			}
		}
		for _, e := range b.index {
			held = append(held, uint32(streamPart(b.z, e, len(p.blocks))))
		}
	}
	slices.Sort(held)
	return held, func(n uint32) []byte {
		z, e := partBlock(uint64(n), len(p.blocks))
		j, _ := slices.BinarySearch(p.blocks[z].index, e)
		return parts[z][j*PartLen : (j+1)*PartLen]
	}
}
