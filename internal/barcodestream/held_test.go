package barcodestream

import (
	"bytes"
	"math"
	"math/rand"
	"testing"
)

// A receiver that stores the frames of an unfinished stream and gives
// them to a new collector goes on where it was, also when some source
// blocks are solved already.
func TestFramesCarryAStreamOver(t *testing.T) {
	r := rand.New(rand.NewSource(21))
	for _, tt := range []struct {
		name    string
		size    int
		frame   int // the capacity of a code
		options []Option
		stop    func(*partial) bool
	}{
		{`sequential`, 50 << 10, 1886, nil, func(p *partial) bool { return p.have > p.k/2 }},
		{`one block`, 50 << 10, 1886, []Option{WithFountain(math.MaxFloat64)}, func(p *partial) bool {
			return len(p.blocks[0].index) > p.k/2
		}},
		// small frames, or all blocks are solved by the same one
		{`blocks solved in part`, 5 * maxBlockParts / 2 * PartLen, 64, []Option{WithFountain(math.MaxFloat64)}, func(p *partial) bool {
			return p.solved > 0
		}},
		{`early name`, 50 << 10, 1886, []Option{WithFountain(math.MaxFloat64), WithEarlyName()}, func(p *partial) bool {
			return p.info.name != ""
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			data := make([]byte, tt.size)
			r.Read(data)
			stream, err := Encode("f.bin", data, tt.options...)
			if err != nil {
				t.Fatal(err)
			}
			id := stream.FileID()
			collector := NewCollector(Limits{})
			var before Progress
			var next uint64
			var last []byte
			for part, frame := range stream.Frames(tt.frame, 0) {
				n := uint64(FrameParts(frame))
				if next = part + n; r.Intn(4) == 0 {
					continue // a code that was not read
				}
				if before, err = collector.AddBytes(frame); err != nil {
					t.Fatal(err)
				}
				// another symbol plan repeats some of the parts
				last = stream.Frame(part+n/2, int(n-n/2))
				if before, err = collector.AddBytes(last); err != nil {
					t.Fatal(err)
				}
				if tt.stop(collector.streams[id]) {
					break
				}
			}
			if before.Done || before.Have == 0 {
				t.Fatalf("stopped at %+v", before)
			}
			frames := collector.Frames(id)
			restored := NewCollector(Limits{})
			var after Progress
			parts := 0
			for _, frame := range frames {
				if after, err = restored.AddBytes(frame); err != nil {
					t.Fatal(err)
				}
				parts += FrameParts(frame)
			}
			after.New, before.New = 0, 0
			if after != before {
				t.Fatalf("restored %+v, want %+v", after, before)
			}
			// the same codes read again are no progress
			if after, err = restored.AddBytes(last); err != nil || after != before {
				t.Errorf("%+v, %v after a repeated code, want %+v", after, err, before)
			}
			if again := restored.Frames(id); len(again) != len(frames) {
				t.Errorf("%d frames from the restored stream, want %d", len(again), len(frames))
			}
			t.Logf("%d of %d parts in %d frames", parts, stream.Parts(), len(frames))
			for _, c := range []*Collector{collector, restored} {
				done := false
				for _, frame := range stream.Frames(1254, next) {
					progress, err := c.AddBytes(frame)
					if err != nil {
						t.Fatal(err)
					}
					if done = progress.Done; done {
						break
					}
				}
				if _, decoded, err := c.FileByID(id); !done || err != nil || !bytes.Equal(decoded, data) {
					t.Fatalf("done %t, %v", done, err)
				}
				if tt.options != nil && c.collectedBytes != int64(stream.Parts())*PartLen {
					t.Errorf("%d bytes counted for a complete stream of %d parts", c.collectedBytes, stream.Parts())
				}
				if c.Frames(id) != nil {
					t.Error("frames of a complete stream")
				}
			}
		})
	}
	if NewCollector(Limits{}).Frames(1) != nil {
		t.Error("frames of a stream that is not held")
	}
}

func TestStreamPartInvertsPartBlock(t *testing.T) {
	for _, z := range []int{1, 2, 3, 7, 512} {
		for _, n := range []uint64{0, 1, 6, 7, 100_003, 1<<32 - 1} {
			block, e := partBlock(n, z)
			if got := streamPart(block, e, z); got != n {
				t.Errorf("part %d of %d blocks: %d", n, z, got)
			}
		}
	}
}
