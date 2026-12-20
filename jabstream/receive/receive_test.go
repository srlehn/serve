package receive

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"testing"

	"github.com/srlehn/serve/internal/barcodestream"
)

// frameCapacity is a small sealed symbol capacity, so short inputs span
// several frames.
const frameCapacity = 84

// sealedStream encodes name and data as sealed frames, as jabstream's
// sender does, without a JAB symbol around them.
func sealedStream(t *testing.T, name string, data []byte, options ...barcodestream.Option) (uint32, [][]byte) {
	t.Helper()
	st, err := barcodestream.Encode(name, data, options...)
	if err != nil {
		t.Fatal(err)
	}
	var frames [][]byte
	for _, raw := range st.Frames(frameCapacity-SealLen, 0) {
		frames = append(frames, Seal(raw))
	}
	return st.FileID(), frames
}

func noise(n int) []byte {
	data := make([]byte, n)
	rand.NewChaCha8([32]byte{7}).Read(data)
	return data
}

func TestSealGoldenVector(t *testing.T) {
	// standard CRC-32C check value: crc of "123456789" is 0xE3069283
	sealed := Seal([]byte(`123456789`))
	want := append([]byte(`123456789`), 0xe3, 0x06, 0x92, 0x83)
	if !bytes.Equal(sealed, want) {
		t.Fatalf("sealed = %x, want %x", sealed, want)
	}
}

func TestOpenFrameTruncationAndCorruption(t *testing.T) {
	_, frames := sealedStream(t, `f.bin`, bytes.Repeat([]byte{0xa5}, 64))
	sealed := frames[0]
	frame, err := OpenFrame(sealed)
	if err != nil {
		t.Fatalf("valid frame rejected: %v", err)
	}
	if !bytes.Equal(sealed[:len(sealed)-SealLen], frame) {
		t.Fatalf("opened frame is not the sealed prefix")
	}

	for _, tt := range []struct {
		name string
		raw  []byte
		want error
	}{
		{`nil`, nil, ErrFrameTooShort},
		{`empty`, []byte{}, ErrFrameTooShort},
		{`one short of minimum`, bytes.Repeat([]byte{1}, minSealedLen-1), ErrFrameTooShort},
		{`truncated tail`, sealed[:len(sealed)-1], ErrFrameChecksum},
		{`truncated to minimum`, sealed[:minSealedLen], ErrFrameChecksum},
		{`zero filled`, make([]byte, minSealedLen), ErrFrameChecksum},
	} {
		if _, err := OpenFrame(tt.raw); !errors.Is(err, tt.want) {
			t.Errorf("%s: err = %v, want %v", tt.name, err, tt.want)
		}
	}

	// flipping any single byte - header, payload, or each checksum
	// byte - must be caught by the envelope
	for _, i := range []int{0, 2, 3, 10, 11, len(sealed) / 2,
		len(sealed) - 4, len(sealed) - 3, len(sealed) - 2, len(sealed) - 1} {
		corrupt := bytes.Clone(sealed)
		corrupt[i] ^= 0x40
		if _, err := OpenFrame(corrupt); !errors.Is(err, ErrFrameChecksum) {
			t.Errorf("byte %d flip: err = %v, want %v", i, err, ErrFrameChecksum)
		}
		if _, ok := FrameID(corrupt); ok {
			t.Errorf("byte %d flip: FrameID accepted corrupt frame", i)
		}
		if _, ok := FrameSeq(corrupt); ok {
			t.Errorf("byte %d flip: FrameSeq accepted corrupt frame", i)
		}
	}
	// an intact seal around something that is no qS frame
	if _, ok := FrameSeq(Seal(make([]byte, minSealedLen))); ok {
		t.Error("FrameSeq accepted a foreign frame")
	}
}

// FrameSeq names a frame by its first part, so consecutive frames
// advance by the parts each carries.
func TestFrameSeqNumbersTheStream(t *testing.T) {
	for _, options := range [][]barcodestream.Option{nil, {barcodestream.WithFountain(3)}} {
		_, frames := sealedStream(t, `f.bin`, noise(300), options...)
		var want uint32
		for _, sealed := range frames {
			if got, ok := FrameSeq(sealed); !ok || got != want {
				t.Fatalf("fountain=%t: FrameSeq = %d/%t, want %d/true", options != nil, got, ok, want)
			}
			want += uint32(barcodestream.FrameParts(sealed[:len(sealed)-SealLen]))
		}
	}
}

func TestFrameIDMatchesStream(t *testing.T) {
	id, frames := sealedStream(t, `f.bin`, noise(300))
	for _, sealed := range frames {
		if got, ok := FrameID(sealed); !ok || got != id {
			t.Fatalf("FrameID = %08x/%t, want %08x/true", got, ok, id)
		}
	}
}

func TestRoundTrip(t *testing.T) {
	data := noise(1000)
	for _, fountain := range []bool{false, true} {
		var options []barcodestream.Option
		if fountain {
			options = append(options, barcodestream.WithFountain(2))
		}
		id, frames := sealedStream(t, `noise.bin`, data, options...)
		c := NewCollector(Limits{})
		for _, sealed := range frames {
			if _, err := c.AddBytes(sealed); err != nil {
				t.Fatal(err)
			}
		}
		name, got, err := c.FileByID(id)
		if err != nil {
			t.Fatalf("fountain=%t: %v", fountain, err)
		}
		if name != `noise.bin` || !bytes.Equal(got, data) {
			t.Fatalf("fountain=%t: round-trip mismatch: name %q, %d bytes", fountain, name, len(got))
		}
		c.Forget(id)
		if c.Done() {
			t.Fatalf("fountain=%t: stream still held after Forget", fountain)
		}
	}
}

// The content of a code of docked symbols is one sealed frame for each,
// padded to the next symbol.
func TestDockedSymbols(t *testing.T) {
	data := noise(1000)
	id, sealed := sealedStream(t, `noise.bin`, data)
	starts := make([]int, len(sealed))
	var code []byte
	for i, frame := range sealed {
		// also a symbol that is too small for a frame
		code = append(code, make([]byte, []int{0, 3, 40}[i%3])...)
		starts[i] = len(code)
		code = append(code, frame...)
	}
	if got, ok := FrameID(code); !ok || got != id {
		t.Errorf("FrameID = %08x/%t, want %08x/true", got, ok, id)
	}
	if part, ok := FrameSeq(code); !ok || part != 0 {
		t.Errorf("FrameSeq = %d/%t, want 0/true", part, ok)
	}
	c := NewCollector(Limits{})
	if p, err := c.AddBytes(code); err != nil || !p.Done {
		t.Fatalf("whole code: %+v, %v", p, err)
	}
	if _, got, err := c.FileByID(id); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("whole code: %d bytes, %v", len(got), err)
	}

	// a damaged symbol costs its own parts and no others, also where
	// the damage looks like the start of a frame
	for i := range sealed {
		damaged := bytes.Clone(code)
		copy(damaged[starts[i]+20:], `qSqS`)
		c := NewCollector(Limits{})
		p, err := c.AddBytes(damaged)
		lost := barcodestream.FrameParts(sealed[i][:len(sealed[i])-SealLen])
		if err != nil || p.Have != p.Total-lost {
			t.Errorf("symbol %d damaged: %+v, %v, want %d parts lost", i, p, err, lost)
		}
		if p, err := c.AddBytes(sealed[i]); err != nil || !p.Done {
			t.Errorf("symbol %d read later: %+v, %v", i, p, err)
		}
	}
	if _, err := OpenFrame(bytes.Repeat([]byte(`qS`), 1<<16)); !errors.Is(err, ErrFrameChecksum) {
		t.Errorf("content of nothing but magic: %v", err)
	}
}

func TestRejectionLeavesCollectorUntouched(t *testing.T) {
	_, frames := sealedStream(t, `f.bin`, []byte(`payload`))
	corrupt := bytes.Clone(frames[0])
	corrupt[5] ^= 0xff
	c := NewCollector(Limits{})
	if _, err := c.AddBytes(corrupt); !errors.Is(err, ErrFrameChecksum) {
		t.Fatalf("corrupt frame err = %v, want %v", err, ErrFrameChecksum)
	}
	if c.Done() {
		t.Fatal("collector holds state from a rejected frame")
	}
	if _, err := c.AddBytes(frames[0]); err != nil {
		t.Fatalf("valid frame after rejection: %v", err)
	}
}

// TestCallerLimits drives each limit through the public constructor with
// a stream that exceeds it, and checks the same stream passes the
// defaults.
func TestCallerLimits(t *testing.T) {
	_, big := sealedStream(t, `big.bin`, noise(4000))
	zerosID, zeros := sealedStream(t, `zeros.bin`, make([]byte, 64<<10))
	_, other := sealedStream(t, `other.bin`, noise(100))

	collectAll := func(c *Collector, frames [][]byte) error {
		for _, sealed := range frames {
			if _, err := c.AddBytes(sealed); err != nil {
				return err
			}
		}
		return nil
	}
	for _, tt := range []struct {
		name   string
		limits Limits
		run    func(*Collector) error
	}{
		{`collected bytes`, Limits{CollectedBytes: 2000}, func(c *Collector) error {
			return collectAll(c, big)
		}},
		{`payload bytes`, Limits{PayloadBytes: 2000}, func(c *Collector) error {
			return collectAll(c, big)
		}},
		{`decoded bytes`, Limits{DecodedBytes: 32 << 10}, func(c *Collector) error {
			if err := collectAll(c, zeros); err != nil {
				return err
			}
			_, _, err := c.FileByID(zerosID)
			return err
		}},
		{`streams`, Limits{Streams: 1}, func(c *Collector) error {
			if err := collectAll(c, big[:1]); err != nil {
				return err
			}
			return collectAll(c, other[:1])
		}},
	} {
		if err := tt.run(NewCollector(tt.limits)); err == nil {
			t.Errorf("%s: limit %+v not enforced", tt.name, tt.limits)
		}
		if err := tt.run(NewCollector(Limits{})); err != nil {
			t.Errorf("%s: default limits rejected the stream: %v", tt.name, err)
		}
	}
}
