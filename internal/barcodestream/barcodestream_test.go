package barcodestream

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"math"
	"math/rand"
	"sort"
	"testing"
)

func TestRejectsInvalidEncodingOptions(t *testing.T) {
	for name, options := range map[string][]Option{
		"nil option":     {nil},
		"redundancy":     {WithFountain(0.5)},
		"nan redundancy": {WithFountain(math.NaN())},
	} {
		if _, err := Encode("file", nil, options...); err == nil {
			t.Errorf("%s: Encode accepted invalid options", name)
		}
	}
	if _, err := PartsPerFrame(headerLen + PartLen - 1); err == nil {
		t.Error("PartsPerFrame accepted a capacity without room for a part")
	}
}

func TestStoredContainerRoundTrip(t *testing.T) {
	data := make([]byte, 3000)
	rand.New(rand.NewSource(1)).Read(data)
	stream, err := Encode("noise.bin", data)
	if err != nil {
		t.Fatal(err)
	}
	if stream.flags&flagStore == 0 {
		t.Fatal("expected store flag for incompressible data")
	}
	collector := NewCollector(Limits{})
	for _, frame := range stream.Frames(84, 0) {
		if _, err := collector.AddBytes(frame); err != nil {
			t.Fatal(err)
		}
	}
	name, decoded, err := collector.File()
	if err != nil {
		t.Fatal(err)
	}
	if name != "noise.bin" || !bytes.Equal(decoded, data) {
		t.Fatalf("round trip returned %q and %d bytes", name, len(decoded))
	}
}

// A folder's archive comes compressed, and is sent as it is even where a
// second pass would find something.
func TestZstdFileIsStored(t *testing.T) {
	data, err := compress([]byte("a file"))
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, make([]byte, 5000)...)
	stream, err := Encode("f.tar.zst", data)
	if err != nil {
		t.Fatal(err)
	}
	if got := stream.Parts() * PartLen; stream.flags&flagStore == 0 || got < len(data) {
		t.Errorf("flags %#x, a message of %d bytes for a file of %d", stream.flags, got, len(data))
	}
	collector := NewCollector(Limits{})
	if _, err := collector.AddBytes(stream.Frame(0, stream.Parts())); err != nil {
		t.Fatal(err)
	}
	if name, decoded, err := collector.File(); err != nil || name != "f.tar.zst" || !bytes.Equal(decoded, data) {
		t.Errorf("round trip returned %q, %d bytes, %v", name, len(decoded), err)
	}
}

func TestWireFingerprint(t *testing.T) {
	data := make([]byte, 512)
	rand.New(rand.NewSource(23)).Read(data)
	// more parts than one source block holds
	large := make([]byte, 300<<10)
	rand.New(rand.NewSource(24)).Read(large)
	tests := []struct {
		name       string
		storedName string
		data       []byte
		options    []Option
		fileID     uint32
		frames     int
		hash       string
	}{
		{
			name:       "sequential",
			storedName: "wire.bin",
			data:       data,
			fileID:     0xb3b858c5,
			frames:     9,
			hash:       "29ea0b2454ead65ca7e153bc051fc7cb01803601cefa50dacc737f93641680bb",
		},
		{
			name:       "compressed",
			storedName: "repeat.txt",
			data:       make([]byte, 4096),
			fileID:     0xdaba7ddb,
			frames:     1,
			hash:       "de0138e0bcacfb0d8f7fcc69796e1207efe87463ca98b57b93549d0da62c4117",
		},
		{
			name:       "fountain",
			storedName: "wire.bin",
			data:       data,
			options:    []Option{WithFountain(2)},
			fileID:     0xb3b858c5,
			frames:     17,
			hash:       "2393f73ea17886b88ca43e825698ee9994bea36d09eef8b511654cf9b669efe6",
		},
		{
			name:       "fountain blocks",
			storedName: "blocks.bin",
			data:       large,
			options:    []Option{WithFountain(2)},
			fileID:     0x8289ee01,
			frames:     9601,
			hash:       "bd8ece90450be477ecdd9413dc288a7d8c4b7e93ee2c3e7aa98d6251209d66d6",
		},
		{
			name:       "early name",
			storedName: "blocks.bin",
			data:       large,
			options:    []Option{WithFountain(2), WithEarlyName()},
			fileID:     0x8289ee01,
			frames:     9601,
			hash:       "8b3ac89c908b0cf9eb7001538c3199d955a081f67729333063b548690c157361",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stream, err := Encode(test.storedName, test.data, test.options...)
			if err != nil {
				t.Fatal(err)
			}
			if stream.FileID() != test.fileID {
				t.Fatalf("file ID = %08x, want %08x", stream.FileID(), test.fileID)
			}
			if frames, _ := stream.NumFrames(84); frames != test.frames {
				t.Fatalf("frames = %d, want %d", frames, test.frames)
			}
			if got := fingerprint(stream); got != test.hash {
				t.Fatalf("wire fingerprint = %s, want %s", got, test.hash)
			}
		})
	}
}

func fingerprint(stream *Stream) string {
	hash := sha256.New()
	for _, frame := range stream.Frames(84, 0) {
		var size [4]byte
		binary.BigEndian.PutUint32(size[:], uint32(len(frame)))
		hash.Write(size[:])
		hash.Write(frame)
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

// The published reference outputs of SplitMix64 from state 0 pin the
// generator that FORMAT.md names.
func TestSplitMix64Reference(t *testing.T) {
	var state uint64
	for i, want := range []uint64{0xe220a8397b1dcdaf, 0x6e789e6aa1b965f4, 0x06c45d188009454f} {
		if got := splitMix64(&state); got != want {
			t.Fatalf("output %d = %#016x, want %#016x", i, got, want)
		}
	}
}

// codedParts returns the coded parts of a live stream from first on,
// one a frame, so that a test can drop and reorder parts freely.
func codedParts(t *testing.T, stream *Stream, first uint64, n int) [][]byte {
	t.Helper()
	var out [][]byte
	for _, frame := range stream.Frames(headerLen+PartLen, first) {
		out = append(out, frame)
		if len(out) == n {
			break
		}
	}
	return out
}

// A receiver that gets coded parts in random order rebuilds the file
// from barely more parts than the message has.
func TestFountainNeedsFewPartsBeyondK(t *testing.T) {
	data := make([]byte, 20<<10)
	rand.New(rand.NewSource(9)).Read(data)
	stream, err := Encode("f.bin", data, WithFountain(math.MaxFloat64))
	if err != nil {
		t.Fatal(err)
	}
	frames := codedParts(t, stream, 0, 3*stream.Parts())
	r := rand.New(rand.NewSource(10))
	const trials = 20
	extra, worst := 0, 0
	for range trials {
		collector := NewCollector(Limits{})
		n := 0
		for _, i := range r.Perm(len(frames)) {
			n++
			progress, err := collector.AddBytes(frames[i])
			if err != nil {
				t.Fatal(err)
			}
			if progress.Done {
				break
			}
		}
		if _, decoded, err := collector.FileByID(stream.FileID()); err != nil || !bytes.Equal(decoded, data) {
			t.Fatalf("rebuilt file: %v", err)
		}
		extra += n - stream.Parts()
		worst = max(worst, n-stream.Parts())
	}
	if mean := float64(extra) / trials; mean > 20 || worst > 40 {
		t.Errorf("k = %d: %.1f parts beyond k on average, %d at most; want at most 20 and 40", stream.Parts(), mean, worst)
	}
}

// One frame of the parts FirstParts asks for completes the file, and one
// of fewer does not.
func TestFirstParts(t *testing.T) {
	for _, options := range [][]Option{nil, {WithFountain(1)}, {WithFountain(math.MaxFloat64)}} {
		for _, size := range []int{0, 1, 40, 700, 5000} {
			data := make([]byte, size)
			rand.New(rand.NewSource(13)).Read(data)
			stream, err := Encode("f.bin", data, options...)
			if err != nil {
				t.Fatal(err)
			}
			done := func(n int) bool {
				progress, err := NewCollector(Limits{}).AddBytes(stream.Frame(0, n))
				if err != nil {
					t.Fatal(err)
				}
				return progress.Done
			}
			n, ok := stream.FirstParts(2000)
			if !ok || uint64(n) > stream.LoopParts() || !done(n) || n > 1 && done(n-1) {
				t.Errorf("%d bytes, %d options: FirstParts = %d, %t", size, len(options), n, ok)
			}
			if _, ok := stream.FirstParts(n); !ok {
				t.Errorf("%d bytes, %d options: %d parts are not enough", size, len(options), n)
			}
			if got, ok := stream.FirstParts(n - 1); ok {
				t.Errorf("%d bytes, %d options: FirstParts = %d with a limit of %d", size, len(options), got, n-1)
			}
		}
	}
}

// A code that is shown still has to complete its file in one reading, as no
// other follows. A block of so many parts is not tried after each of them.
func TestStillCodeCompletesALargerFile(t *testing.T) {
	for size := 8184; size < 24<<10; size += 1237 {
		data := make([]byte, size)
		rand.New(rand.NewSource(int64(size))).Read(data)
		for _, options := range [][]Option{{WithFountain(math.MaxFloat64)}, {WithFountain(math.MaxFloat64), WithEarlyName()}} {
			stream, err := Encode("f.bin", data, options...)
			if err != nil {
				t.Fatal(err)
			}
			first, ok := stream.FirstParts(4000)
			if !ok {
				t.Fatalf("%d bytes: 4000 parts are not enough", size)
			}
			for n := first; n < first+3; n++ {
				if progress, err := NewCollector(Limits{}).AddBytes(stream.Frame(0, n)); err != nil || !progress.Done {
					t.Errorf("%d bytes in %d parts, a code of %d: %+v, %v", size, stream.Parts(), n, progress, err)
				}
			}
		}
	}
}

// A file may come from a live sender and then from an exported animation,
// which differ in how they send it, but not in its ID. The receiver goes along
// with the one that is on screen.
func TestCollectorFollowsAnotherWayOfSending(t *testing.T) {
	data := make([]byte, 3000)
	rand.New(rand.NewSource(14)).Read(data)
	fountain, err := Encode("f.bin", data, WithFountain(math.MaxFloat64))
	if err != nil {
		t.Fatal(err)
	}
	sequential, err := Encode("f.bin", data)
	if err != nil || sequential.FileID() != fountain.FileID() {
		t.Fatalf("not one file: %v", err)
	}
	for _, streams := range [][2]*Stream{{fountain, sequential}, {sequential, fountain}} {
		collector := NewCollector(Limits{})
		if progress, err := collector.AddBytes(streams[0].Frame(0, 100)); err != nil || progress.Have != 100 {
			t.Fatalf("%+v, %v", progress, err)
		}
		n, _ := streams[1].FirstParts(1000)
		progress, err := collector.AddBytes(streams[1].Frame(0, n))
		if err != nil || !progress.Done || !progress.Restarted {
			t.Fatalf("the other way: %+v, %v", progress, err)
		}
		if _, got, err := collector.FileByID(progress.FileID); err != nil || !bytes.Equal(got, data) {
			t.Errorf("%d bytes, %v", len(got), err)
		}
		collector.Forget(progress.FileID)
		if collector.collectedBytes != 0 {
			t.Errorf("%d bytes stay reserved", collector.collectedBytes)
		}
	}
	// without room for the other way, what is held stays
	collector := NewCollector(Limits{CollectedBytes: collectCost(sequential.Parts(), false)})
	if _, err := collector.AddBytes(sequential.Frame(0, 100)); err != nil {
		t.Fatal(err)
	}
	if progress, err := collector.AddBytes(fountain.Frame(0, 100)); err == nil || progress.Have != 100 {
		t.Errorf("without room: %+v, %v", progress, err)
	}
	if progress, err := collector.AddBytes(sequential.Frame(100, 1)); err != nil || progress.Have != 101 {
		t.Errorf("without room, later: %+v, %v", progress, err)
	}
}

// A message of several source blocks is whole once every block is
// solved; frames of many parts feed all blocks alike, so they finish
// together.
func TestFountainBlocksRebuildTheFile(t *testing.T) {
	data := make([]byte, 400<<10)
	rand.New(rand.NewSource(11)).Read(data)
	stream, err := Encode("f.bin", data, WithFountain(math.MaxFloat64))
	if err != nil {
		t.Fatal(err)
	}
	if blocks(stream.Parts()) < 2 {
		t.Fatalf("k = %d fits one block", stream.Parts())
	}
	collector := NewCollector(Limits{})
	parts := 0
	r := rand.New(rand.NewSource(12))
	for _, frame := range stream.Frames(1886, 0) {
		if r.Intn(3) == 0 {
			continue // a frame the camera missed
		}
		progress, err := collector.AddBytes(frame)
		if err != nil {
			t.Fatal(err)
		}
		parts += (len(frame) - headerLen) / PartLen
		if progress.Done {
			break
		}
	}
	if _, decoded, err := collector.FileByID(stream.FileID()); err != nil || !bytes.Equal(decoded, data) {
		t.Fatalf("rebuilt file: %v", err)
	}
	if limit := stream.Parts() + stream.Parts()/200 + 234; parts > limit {
		t.Errorf("k = %d in %d blocks: %d parts taken, want at most %d", stream.Parts(), blocks(stream.Parts()), parts, limit)
	}
}

// The products behind the block boundaries pass 32 bits for the largest
// files, also where an int has no more.
func TestBlocksCoverTheLargestMessage(t *testing.T) {
	for _, k := range []int{1, maxBlockParts, maxBlockParts + 1, 8<<20 + 1, maxParts} {
		z, next := blocks(k), 0
		for i := range z {
			lo, hi := blockRange(k, z, i)
			if lo != next || hi <= lo || hi-lo > maxBlockParts {
				t.Fatalf("%d parts, block %d of %d: [%d, %d) after %d", k, i, z, lo, hi, next)
			}
			next = hi
		}
		if next != k {
			t.Errorf("%d parts: the blocks end at %d", k, next)
		}
	}
}

// A receiver that joins late and reads every second or fourth symbol,
// each of fewer parts than there are blocks, still feeds every block,
// and finishes within what the collector reserves for the stream while
// the camera reads every symbol twice.
func TestSteadyReaderFeedsEveryBlock(t *testing.T) {
	data := make([]byte, 300<<10)
	rand.New(rand.NewSource(15)).Read(data)
	stream, err := Encode("f.bin", data, WithFountain(math.MaxFloat64))
	if err != nil {
		t.Fatal(err)
	}
	if z := blocks(stream.Parts()); z != 2 {
		t.Fatalf("k = %d makes %d blocks, want 2", stream.Parts(), z)
	}
	for _, stride := range []int{2, 4} {
		collector := NewCollector(Limits{CollectedBytes: collectCost(stream.Parts(), true)})
		var progress Progress
		shown, read := 0, 0
		for _, frame := range stream.Frames(headerLen+PartLen, 1000) {
			if shown++; shown%stride != 0 {
				continue
			}
			for range 2 {
				if progress, err = collector.AddBytes(frame); err != nil {
					t.Fatalf("stride %d, frame %d: %v", stride, shown, err)
				}
			}
			if read++; progress.Done {
				break
			}
		}
		if _, decoded, err := collector.FileByID(stream.FileID()); err != nil || !bytes.Equal(decoded, data) {
			t.Fatalf("stride %d: rebuilt file: %v", stride, err)
		}
		if limit := stream.Parts() + stream.Parts()/100; read > limit {
			t.Errorf("stride %d, k = %d: %d parts read, want at most %d", stride, stream.Parts(), read, limit)
		}
	}
}

// One pass of a finite loop rebuilds the file, however small the file
// and the redundancy, after narrow frames of another plan that its
// own frames overlap.
func TestFiniteLoopRebuildsTheFile(t *testing.T) {
	r := rand.New(rand.NewSource(14))
	for _, size := range []int{0, 1, 100, 3000, 16 << 10} {
		data := make([]byte, size)
		r.Read(data)
		// the name takes some of the parts, so the loop must be longer
		stream, err := Encode("f.bin", data, WithFountain(1), WithEarlyName())
		if err != nil {
			t.Fatal(err)
		}
		collector := NewCollector(Limits{})
		for _, frame := range codedParts(t, stream, 0, 10) {
			if _, err := collector.AddBytes(frame); err != nil {
				t.Fatal(err)
			}
		}
		for _, frame := range stream.Frames(200, 0) {
			if _, err := collector.AddBytes(frame); err != nil {
				t.Fatal(err)
			}
		}
		if _, decoded, err := collector.FileByID(stream.FileID()); err != nil || !bytes.Equal(decoded, data) {
			t.Fatalf("%d bytes, k = %d in a loop of %d parts: %v", size, stream.Parts(), stream.LoopParts(), err)
		}
	}
}

// A sender that changes its symbol plan mid-stream, as a new request
// of the same file with other colors or error correction does, goes on
// with the parts after the last it sent, and the receiver keeps what
// it has: parts fit every plan alike.
func TestPlanChangeKeepsProgress(t *testing.T) {
	data := make([]byte, 50<<10)
	rand.New(rand.NewSource(13)).Read(data)
	for _, options := range [][]Option{nil, {WithFountain(math.MaxFloat64)}} {
		first, err := Encode("f.bin", data, options...)
		if err != nil {
			t.Fatal(err)
		}
		// the stream of the second request is encoded anew
		second, err := Encode("f.bin", data, options...)
		if err != nil {
			t.Fatal(err)
		}
		collector := NewCollector(Limits{})
		var next uint64
		for part, frame := range first.Frames(1886, 0) {
			if _, err := collector.AddBytes(frame); err != nil {
				t.Fatal(err)
			}
			next = part + uint64(len(frame)-headerLen)/PartLen
			if next > uint64(first.Parts()/2) {
				break
			}
		}
		done := false
		for _, frame := range second.Frames(1254, next) {
			progress, err := collector.AddBytes(frame)
			if err != nil {
				t.Fatal(err)
			}
			if done = progress.Done; done {
				break
			}
		}
		if _, decoded, err := collector.FileByID(first.FileID()); !done || err != nil || !bytes.Equal(decoded, data) {
			t.Fatalf("fountain %v: done %t after the plan change, %v", options != nil, done, err)
		}
	}
}

// Frames from a part on yields each part of the loop once, wrapping
// round, and FrameSeq names each frame's first part.
func TestFramesRotateTheLoop(t *testing.T) {
	data := make([]byte, 3000)
	rand.New(rand.NewSource(3)).Read(data)
	for _, options := range [][]Option{nil, {WithFountain(2)}} {
		stream, err := Encode("noise.bin", data, options...)
		if err != nil {
			t.Fatal(err)
		}
		const capacity = 84
		want := map[uint64][]byte{}
		for part, frame := range stream.Frames(capacity, 0) {
			for i := 0; headerLen+i*PartLen < len(frame); i++ {
				want[part+uint64(i)] = frame[headerLen+i*PartLen : headerLen+(i+1)*PartLen]
			}
		}
		loop := stream.LoopParts()
		if uint64(len(want)) != loop {
			t.Fatalf("fountain %v: %d parts in the loop, want %d", options != nil, len(want), loop)
		}
		for _, first := range []uint64{1, 7, loop - 1, loop, loop + 2} {
			seen := 0
			for part, frame := range stream.Frames(capacity, first) {
				if seq, ok := FrameSeq(frame); !ok || uint64(seq) != part {
					t.Fatalf("fountain %v, first %d: FrameSeq = %d/%t, want %d", options != nil, first, seq, ok, part)
				}
				for i := 0; headerLen+i*PartLen < len(frame); i++ {
					if !bytes.Equal(frame[headerLen+i*PartLen:headerLen+(i+1)*PartLen], want[(part+uint64(i))%loop]) {
						t.Fatalf("fountain %v, first %d: part %d differs", options != nil, first, part+uint64(i))
					}
					seen++
				}
			}
			if uint64(seen) != loop {
				t.Fatalf("fountain %v, first %d: yielded %d parts, want %d", options != nil, first, seen, loop)
			}
		}
	}
}

func TestDuplicateFramesAreFree(t *testing.T) {
	data := make([]byte, 5000)
	rand.New(rand.NewSource(4)).Read(data)
	for _, options := range [][]Option{nil, {WithFountain(2)}} {
		stream, err := Encode("f.bin", data, options...)
		if err != nil {
			t.Fatal(err)
		}
		collector := NewCollector(Limits{})
		var once Progress
		for _, frame := range stream.Frames(200, 0) {
			if once, err = collector.AddBytes(frame); err != nil {
				t.Fatal(err)
			}
			again, err := collector.AddBytes(frame)
			want := once
			want.New = 0
			if err != nil || again != want {
				t.Fatalf("fountain %v: a frame again gave %+v, %v, want %+v", options != nil, again, err, want)
			}
			if once.Done {
				break
			}
		}
		if !once.Done {
			t.Fatalf("fountain %v: not done after one loop", options != nil)
		}
	}
}

// Encode admits just the streams a collector with the default limits
// takes, and those include a 64 MiB file, serve's largest barcode
// transfer, in both modes.
func TestEncodeAdmitsWhatReceiversTake(t *testing.T) {
	for _, flags := range []byte{0, flagFountain} {
		fountain := flags&flagFountain != 0
		largest := sort.Search(maxParts+1, func(k int) bool { return !receivable(k+1, 0, fountain) })
		if want := (64<<20 + 4096) / PartLen; largest < want {
			t.Errorf("flags %#x: Encode admits %d parts at most, want %d", flags, largest, want)
		}
		for k, ok := range map[int]bool{largest: true, largest + 1: false} {
			raw := make([]byte, headerLen+PartLen)
			header{flags: flags, fileID: 1, k: k}.marshal(raw)
			if _, err := NewCollector(Limits{}).AddBytes(raw); (err == nil) != ok {
				t.Errorf("flags %#x, k = %d: collector error %v, want one %t", flags, k, err, !ok)
			}
		}
	}
}

func TestRejectsMalformedFrames(t *testing.T) {
	frame := func(flags byte, part uint32, k, parts int) []byte {
		raw := make([]byte, headerLen+parts)
		header{flags: flags, fileID: 1, part: part, k: k}.marshal(raw)
		return raw
	}
	wrongVersion := frame(0, 0, 1, PartLen)
	wrongVersion[2] = 3 << 4
	for name, raw := range map[string][]byte{
		"short":          []byte("qS"),
		"magic":          append([]byte("xS"), frame(0, 0, 1, PartLen)[2:]...),
		"version":        wrongVersion,
		"early name":     frame(flagInfo, 0, 1, PartLen),
		"no parts named": frame(0, 0, 0, PartLen),
		"no part":        frame(0, 0, 1, 0),
		"partial part":   frame(0, 0, 2, PartLen+3),
		"past the end":   frame(0, 1, 2, 2*PartLen),
	} {
		if _, err := NewCollector(Limits{}).AddBytes(raw); err == nil {
			t.Errorf("%s: collector accepted the frame", name)
		}
	}
}

func TestLimitsDefaults(t *testing.T) {
	want := Limits{
		CollectedBytes: defaultMaxCollectedBytes,
		PayloadBytes:   defaultMaxPayloadBytes,
		DecodedBytes:   defaultMaxDecodedBytes,
		Streams:        defaultMaxStreams,
	}
	for _, limits := range []Limits{{}, {CollectedBytes: -1, PayloadBytes: -1, DecodedBytes: -1, Streams: -1}} {
		if got := NewCollector(limits).limits; got != want {
			t.Errorf("NewCollector(%+v) limits = %+v, want %+v", limits, got, want)
		}
	}
	custom := Limits{CollectedBytes: 1, PayloadBytes: 2, DecodedBytes: 3, Streams: 4}
	if got := NewCollector(custom).limits; got != custom {
		t.Errorf("NewCollector(%+v) limits = %+v", custom, got)
	}
}

func sequentialFrame(id uint32, k int) []byte {
	raw := make([]byte, headerLen+PartLen)
	header{fileID: id, k: k}.marshal(raw)
	return raw
}

func TestCollectorRejectsStreamOverCollectionLimit(t *testing.T) {
	collector := NewCollector(Limits{CollectedBytes: 8, DecodedBytes: 1024})
	if _, err := collector.AddBytes(sequentialFrame(1, 2)); err == nil {
		t.Fatal("collector accepted a stream above its collection limit")
	}
	fountain := make([]byte, headerLen+PartLen)
	header{flags: flagFountain, fileID: 2, k: 2}.marshal(fountain)
	if _, err := NewCollector(Limits{CollectedBytes: collectCost(2, true) - 1}).AddBytes(fountain); err == nil {
		t.Fatal("collector accepted a fountain stream above its collection limit")
	}
}

func TestCollectorCollectionLimitIsGlobalAndForgetReleasesIt(t *testing.T) {
	// one stream of a part holds the part and its bitset word
	collector := NewCollector(Limits{CollectedBytes: 20, DecodedBytes: 1024})
	if _, err := collector.AddBytes(sequentialFrame(1, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := collector.AddBytes(sequentialFrame(2, 1)); err == nil {
		t.Fatal("collector exceeded its global collection limit")
	}
	if _, ok := collector.streams[2]; ok {
		t.Fatal("collector retained a stream whose first frame was rejected")
	}
	collector.Forget(1)
	if _, err := collector.AddBytes(sequentialFrame(2, 1)); err != nil {
		t.Fatalf("collector did not release forgotten stream memory: %v", err)
	}
}

func TestCollectorBoundsActiveStreams(t *testing.T) {
	collector := NewCollector(Limits{CollectedBytes: 1024, DecodedBytes: 1024, Streams: 1})
	if _, err := collector.AddBytes(sequentialFrame(1, 2)); err != nil {
		t.Fatal(err)
	}
	if _, err := collector.AddBytes(sequentialFrame(2, 2)); err == nil {
		t.Fatal("collector exceeded its active stream limit")
	}
	collector.Forget(1)
	if _, err := collector.AddBytes(sequentialFrame(2, 2)); err != nil {
		t.Fatalf("collector did not release a forgotten stream slot: %v", err)
	}
}

func TestCollectorBoundsDecompressedContainer(t *testing.T) {
	stream, err := Encode("large.txt", bytes.Repeat([]byte(`x`), 4096))
	if err != nil {
		t.Fatal(err)
	}
	collector := NewCollector(Limits{DecodedBytes: 1024})
	for _, raw := range stream.Frames(84, 0) {
		if _, err := collector.AddBytes(raw); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := collector.File(); err == nil {
		t.Fatal("collector decoded a container above its output limit")
	}
}

func TestCollectorBoundsPayload(t *testing.T) {
	for _, flags := range []byte{0, flagFountain} {
		raw := make([]byte, headerLen+PartLen)
		header{flags: flags, fileID: 1, k: 2}.marshal(raw)
		if _, err := NewCollector(Limits{PayloadBytes: 2*PartLen - 1}).AddBytes(raw); err == nil {
			t.Errorf("flags %#x: collector accepted a message above its payload limit", flags)
		}
		if _, err := NewCollector(Limits{PayloadBytes: 2 * PartLen}).AddBytes(raw); err != nil {
			t.Errorf("flags %#x: collector rejected a message at its payload limit: %v", flags, err)
		}
	}
}

// zstdRawFrame is a minimal zstd frame (RFC 8878) declaring a window of
// 1<<windowLog bytes and holding one raw block with the single byte 0,
// which is an empty container: no name, no data.
func zstdRawFrame(windowLog byte) []byte {
	return []byte{
		0x28, 0xb5, 0x2f, 0xfd, // magic
		0x00,                  // no content size, no single segment, no checksum, no dictionary
		(windowLog - 10) << 3, // window descriptor: exponent, mantissa 0
		0x09, 0x00, 0x00,      // last block, raw, size 1
		0x00,
	}
}

func TestCollectorBoundsZstdWindow(t *testing.T) {
	for _, tt := range []struct {
		windowLog byte
		ok        bool
	}{
		{23, true}, // the encoder's window
		{24, false},
	} {
		payload := zstdRawFrame(tt.windowLog)
		msg := binary.AppendUvarint(nil, uint64(len(payload)))
		msg = append(msg, payload...)
		k := (len(msg) + PartLen - 1) / PartLen
		raw := make([]byte, headerLen+k*PartLen)
		header{fileID: crc32.Checksum(payload, crcTable), k: k}.marshal(raw)
		copy(raw[headerLen:], msg)
		collector := NewCollector(Limits{})
		if _, err := collector.AddBytes(raw); err != nil {
			t.Fatal(err)
		}
		_, data, err := collector.File()
		if tt.ok && (err != nil || len(data) != 0) {
			t.Errorf("window 1<<%d: got %d bytes, err %v; want an empty file", tt.windowLog, len(data), err)
		}
		if !tt.ok && err == nil {
			t.Errorf("window 1<<%d: collector accepted a window above %d bytes", tt.windowLog, maxZstdWindow)
		}
	}
}
