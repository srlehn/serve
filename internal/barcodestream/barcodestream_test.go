package barcodestream

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"math"
	"math/rand"
	"testing"
)

func TestRejectsInvalidEncodingOptions(t *testing.T) {
	tests := []struct {
		name     string
		capacity int
		options  []Option
	}{
		{name: "capacity", capacity: headerLen},
		{name: "nil option", capacity: 84, options: []Option{nil}},
		{name: "redundancy", capacity: 84, options: []Option{WithFountain(0.5)}},
		{name: "nan redundancy", capacity: 84, options: []Option{WithFountain(math.NaN())}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := Encode("file", nil, test.capacity, test.options...); err == nil {
				t.Fatal("Encode accepted invalid options")
			}
		})
	}
}

func TestStoredContainerRoundTrip(t *testing.T) {
	data := make([]byte, 3000)
	rand.New(rand.NewSource(1)).Read(data)
	stream, err := Encode("noise.bin", data, 84)
	if err != nil {
		t.Fatal(err)
	}
	if stream.flags&flagStore == 0 {
		t.Fatal("expected store flag for incompressible data")
	}

	collector := NewCollector(Limits{})
	for frame := range stream.FrameBytes() {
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

func TestWireFingerprint(t *testing.T) {
	data := make([]byte, 512)
	rand.New(rand.NewSource(23)).Read(data)
	// more source blocks than one group holds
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
			frames:     8,
			hash:       "3657bd0f05972f06432fdb31bafd0b8d9f559104ecd186c349d27508948fec2e",
		},
		{
			name:       "compressed",
			storedName: "repeat.txt",
			data:       make([]byte, 4096),
			fileID:     0xdaba7ddb,
			frames:     1,
			hash:       "1696f5125bedc7e87acba6803bb577fe2a794c27f0ce84c8c6b34ff60495faeb",
		},
		{
			name:       "fountain",
			storedName: "wire.bin",
			data:       data,
			options:    []Option{WithFountain(2)},
			fileID:     0xb3b858c5,
			frames:     16,
			hash:       "6a143934daa01c35176a1e5df834445f646445ff19a092c6474cb0a57d90f108",
		},
		{
			name:       "fountain groups",
			storedName: "groups.bin",
			data:       large,
			options:    []Option{WithFountain(2)},
			fileID:     0xfa77ec35,
			frames:     8418,
			hash:       "f3ae98cf0c2d26799e7d528bb90a4816e7cae0849b2b7c01a079a1aa50644484",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stream, err := Encode(test.storedName, test.data, 84, test.options...)
			if err != nil {
				t.Fatal(err)
			}
			if stream.FileID() != test.fileID {
				t.Fatalf("file ID = %08x, want %08x", stream.FileID(), test.fileID)
			}
			if stream.NumFrames() != test.frames {
				t.Fatalf("frames = %d, want %d", stream.NumFrames(), test.frames)
			}
			if got := fingerprint(stream); got != test.hash {
				t.Fatalf("wire fingerprint = %s, want %s", got, test.hash)
			}
		})
	}
}

// TestFountainGoesOnPastItsFirstCodes checks that a long redundancy
// yields every code of the format once, and that the codes after the
// first 2k rebuild the file without any of those.
func TestFountainGoesOnPastItsFirstCodes(t *testing.T) {
	data := make([]byte, 1000)
	rand.New(rand.NewSource(5)).Read(data)
	for _, redundancy := range []float64{math.MaxUint16 + 1, math.MaxFloat64} {
		stream, err := Encode("long.bin", data, 84, WithFountain(redundancy))
		if err != nil {
			t.Fatal(err)
		}
		if stream.NumFrames() != math.MaxUint16+1 {
			t.Fatalf("redundancy %g: %d frames, want one for each seed", redundancy, stream.NumFrames())
		}
		collector := NewCollector(Limits{})
		next, done := 0, false
		for frame := range stream.FrameBytes() {
			seq, ok := FrameSeq(frame)
			if !ok || int(seq) != next {
				t.Fatalf("redundancy %g: FrameSeq = %d/%t, want %d/true", redundancy, seq, ok, next)
			}
			next++
			if next <= 2*stream.k || done {
				continue
			}
			progress, err := collector.AddBytes(frame)
			if err != nil {
				t.Fatal(err)
			}
			done = progress.Done
		}
		if next != stream.NumFrames() {
			t.Fatalf("redundancy %g: yielded %d frames, want %d", redundancy, next, stream.NumFrames())
		}
		name, decoded, err := collector.FileByID(stream.FileID())
		if err != nil {
			t.Fatal(err)
		}
		if name != "long.bin" || !bytes.Equal(decoded, data) {
			t.Fatalf("redundancy %g: later codes returned %q and %d bytes", redundancy, name, len(decoded))
		}
	}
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

// A receiver that gets random codes rebuilds the file from barely more
// codes than source blocks; that is what the composition is for.
func TestFountainNeedsFewCodesBeyondK(t *testing.T) {
	data := make([]byte, 100<<10)
	rand.New(rand.NewSource(9)).Read(data)
	stream, err := Encode("f.bin", data, 1886, WithFountain(math.MaxUint16+1))
	if err != nil {
		t.Fatal(err)
	}
	var frames [][]byte
	for frame := range stream.FrameBytes() {
		frames = append(frames, frame)
	}
	r := rand.New(rand.NewSource(10))
	const trials = 30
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
		extra += n - stream.k
		worst = max(worst, n-stream.k)
	}
	if mean := float64(extra) / trials; mean > 3 || worst > 10 {
		t.Errorf("k = %d: %.2f codes beyond k on average, %d at most; want at most 3 and 10", stream.k, mean, worst)
	}
}

// TestFountainGroupsRebuildTheFile checks a stream of more source
// blocks than one group holds: the groups are solved apart, and the
// file is whole once all of them are.
func TestFountainGroupsRebuildTheFile(t *testing.T) {
	data := make([]byte, 80<<10)
	rand.New(rand.NewSource(11)).Read(data)
	stream, err := Encode("f.bin", data, headerLen+16, WithFountain(2))
	if err != nil {
		t.Fatal(err)
	}
	if groups(stream.k) < 2 {
		t.Fatalf("k = %d fits one group", stream.k)
	}
	var frames [][]byte
	for frame := range stream.FrameBytes() {
		frames = append(frames, frame)
	}
	collector := NewCollector(Limits{})
	n := 0
	for _, i := range rand.New(rand.NewSource(12)).Perm(len(frames)) {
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
	if extra := n - stream.k; extra > stream.k/20 {
		t.Errorf("k = %d in %d groups: %d codes beyond k, want at most %d", stream.k, groups(stream.k), extra, stream.k/20)
	}
}

// TestCollectorTakesTheLargestStreams checks that the default limits
// take a stream of as many source blocks as the format allows, and a
// 64 MiB file, serve's largest barcode transfer, at a JAB block.
func TestCollectorTakesTheLargestStreams(t *testing.T) {
	for _, geometry := range []struct{ k, blockLen int }{
		{math.MaxUint16, 704}, // the default QR symbol
		{math.MaxUint16, 1024},
		{(64<<20)/1875 + 1, 1875}, // the default JAB symbol
	} {
		raw := make([]byte, headerLen+geometry.blockLen)
		header{flags: flagFountain, fileID: 1, total: uint16(geometry.k)}.marshal(raw)
		if _, err := NewCollector(Limits{}).AddBytes(raw); err != nil {
			t.Errorf("k = %d, blocks of %d bytes: %v", geometry.k, geometry.blockLen, err)
		}
	}
}

func TestFrameBytesFromRotatesTheLoop(t *testing.T) {
	data := make([]byte, 3000)
	rand.New(rand.NewSource(3)).Read(data)
	for _, options := range [][]Option{nil, {WithFountain(2)}} {
		stream, err := Encode("noise.bin", data, 84, options...)
		if err != nil {
			t.Fatal(err)
		}
		var loop [][]byte
		for frame := range stream.FrameBytes() {
			loop = append(loop, frame)
		}
		n := len(loop)
		for _, first := range []int{0, 1, n - 1, n, n + 2, -1} {
			i := 0
			for frame := range stream.FrameBytesFrom(first) {
				want := loop[((first+i)%n+n)%n]
				if !bytes.Equal(frame, want) {
					t.Fatalf("fountain %v, first %d: frame %d differs from loop frame %d", options != nil, first, i, ((first+i)%n+n)%n)
				}
				i++
			}
			if i != n {
				t.Fatalf("fountain %v, first %d: yielded %d frames, want %d", options != nil, first, i, n)
			}
		}
	}
}

func fingerprint(stream *Stream) string {
	hash := sha256.New()
	for frame := range stream.FrameBytes() {
		var size [4]byte
		binary.BigEndian.PutUint32(size[:], uint32(len(frame)))
		hash.Write(size[:])
		hash.Write(frame)
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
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

func TestCollectorRejectsStreamOverCollectionLimit(t *testing.T) {
	collector := NewCollector(Limits{CollectedBytes: 8, DecodedBytes: 1024})
	raw := make([]byte, headerLen+5)
	header{fileID: 1, seq: 0, total: 2}.marshal(raw)
	if _, err := collector.AddBytes(raw); err == nil {
		t.Fatal("collector accepted frame geometry above its collection limit")
	}
}

func TestCollectorCollectionLimitIsGlobalAndForgetReleasesIt(t *testing.T) {
	collector := NewCollector(Limits{CollectedBytes: 10, DecodedBytes: 1024})
	frame := func(id uint32) []byte {
		raw := make([]byte, headerLen+6)
		header{fileID: id, seq: 0, total: 1}.marshal(raw)
		return raw
	}
	if _, err := collector.AddBytes(frame(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := collector.AddBytes(frame(2)); err == nil {
		t.Fatal("collector exceeded its global collection limit")
	}
	if _, ok := collector.streams[2]; ok {
		t.Fatal("collector retained a stream whose first frame was rejected")
	}
	collector.Forget(1)
	if _, err := collector.AddBytes(frame(2)); err != nil {
		t.Fatalf("collector did not release forgotten stream memory: %v", err)
	}
}

func TestCollectorBoundsActiveStreams(t *testing.T) {
	collector := NewCollector(Limits{CollectedBytes: 1024, DecodedBytes: 1024, Streams: 1})
	frame := func(id uint32) []byte {
		raw := make([]byte, headerLen+1)
		header{fileID: id, seq: 0, total: 2}.marshal(raw)
		return raw
	}
	if _, err := collector.AddBytes(frame(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := collector.AddBytes(frame(2)); err == nil {
		t.Fatal("collector exceeded its active stream limit")
	}
	collector.Forget(1)
	if _, err := collector.AddBytes(frame(2)); err != nil {
		t.Fatalf("collector did not release a forgotten stream slot: %v", err)
	}
}

func TestCollectorBoundsFrameCount(t *testing.T) {
	collector := NewCollector(Limits{CollectedBytes: 1024, DecodedBytes: 1024})
	collector.maxFrames = 1
	frame := func(seq uint16) []byte {
		raw := make([]byte, headerLen+1)
		header{fileID: 1, seq: seq, total: 2}.marshal(raw)
		return raw
	}
	if _, err := collector.AddBytes(frame(0)); err != nil {
		t.Fatal(err)
	}
	if _, err := collector.AddBytes(frame(1)); err == nil {
		t.Fatal("collector exceeded its frame count limit")
	}
}

func TestCollectorBoundsDecompressedContainer(t *testing.T) {
	stream, err := Encode("large.txt", bytes.Repeat([]byte(`x`), 4096), 84)
	if err != nil {
		t.Fatal(err)
	}
	collector := NewCollector(Limits{DecodedBytes: 1024})
	for raw := range stream.FrameBytes() {
		if _, err := collector.AddBytes(raw); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := collector.File(); err == nil {
		t.Fatal("collector decoded a container above its output limit")
	}
}

func TestCollectorBoundsSequentialPayload(t *testing.T) {
	collector := NewCollector(Limits{PayloadBytes: 10})
	frame := func(seq uint16, chunkLen int) []byte {
		raw := make([]byte, headerLen+chunkLen)
		header{fileID: 1, seq: seq, total: 3}.marshal(raw)
		return raw
	}
	// a short first chunk passes the geometry check; the sum of the
	// chunks held is what bounds the payload
	if _, err := collector.AddBytes(frame(2, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := collector.AddBytes(frame(0, 6)); err != nil {
		t.Fatal(err)
	}
	if _, err := collector.AddBytes(frame(1, 6)); err == nil {
		t.Fatal("collector assembled a sequential payload above its limit")
	}
}

func TestCollectorBoundsFountainPayload(t *testing.T) {
	frame := func() []byte {
		raw := make([]byte, headerLen+4)
		header{flags: flagFountain, fileID: 1, seq: 0, total: 4}.marshal(raw)
		return raw
	}
	if _, err := NewCollector(Limits{PayloadBytes: 15}).AddBytes(frame()); err == nil {
		t.Fatal("collector accepted a fountain message above its payload limit")
	}
	if _, err := NewCollector(Limits{PayloadBytes: 16}).AddBytes(frame()); err != nil {
		t.Fatalf("collector rejected a fountain message at its payload limit: %v", err)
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
		raw := make([]byte, headerLen+len(payload))
		header{fileID: crc32.Checksum(payload, crcTable), seq: 0, total: 1}.marshal(raw)
		copy(raw[headerLen:], payload)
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
