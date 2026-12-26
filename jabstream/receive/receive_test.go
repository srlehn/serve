package receive

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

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

// dockedCode encodes data as the sealed frames of one code's symbols,
// the first whole and the others docked.
func dockedCode(t *testing.T, name string, data []byte) (uint32, [][]byte) {
	t.Helper()
	st, err := barcodestream.Encode(name, data)
	if err != nil {
		t.Fatal(err)
	}
	var sealed [][]byte
	for part, raw := range st.Frames(frameCapacity-SealLen, 0) {
		if len(sealed) == 0 {
			sealed = append(sealed, Seal(raw))
		} else {
			sealed = append(sealed, SealDocked(raw, int(part)))
		}
	}
	return st.FileID(), sealed
}

// partsIn returns the parts in the symbol i of a code.
func partsIn(sealed [][]byte, i int) int {
	if i == 0 {
		return (len(sealed[i]) - headerLen - SealLen) / barcodestream.PartLen
	}
	return DockedParts(len(sealed[i]))
}

func TestSealDockedGoldenVector(t *testing.T) {
	st, err := barcodestream.Encode(`f.bin`, noise(100))
	if err != nil {
		t.Fatal(err)
	}
	whole := st.Frame(3, 2)
	got := SealDocked(whole, 3)
	want := append([]byte{0x80, 3}, whole[headerLen:]...)
	want = append(want, Seal(bytes.Clone(whole))[len(whole):]...)
	if !bytes.Equal(got, want) {
		t.Errorf("docked frame = %x, want %x", got, want)
	}
}

// The content of a code of docked symbols is one sealed frame for each,
// padded to the next symbol.
func TestDockedSymbols(t *testing.T) {
	data := noise(500)
	id, sealed := dockedCode(t, `noise.bin`, data)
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
	// the damage looks like the start of a frame or nothing of it is left
	for name, damage := range map[string]func([]byte){
		`magic`: func(symbol []byte) { copy(symbol[20:], `qSqS`) },
		`start`: func(symbol []byte) { symbol[0] ^= 0xff },
		`noise`: func(symbol []byte) { rand.NewChaCha8([32]byte{8}).Read(symbol) },
		`ones`:  func(symbol []byte) { copy(symbol, bytes.Repeat([]byte{0xff}, len(symbol))) },
		`zeros`: func(symbol []byte) { clear(symbol) },
	} {
		for i := 1; i < len(sealed); i++ {
			damaged := bytes.Clone(code)
			damage(damaged[starts[i] : starts[i]+len(sealed[i])])
			c := NewCollector(Limits{})
			p, err := c.AddBytes(damaged)
			if lost := partsIn(sealed, i); err != nil || p.Have != p.Total-lost {
				t.Errorf("%s in symbol %d: %+v, %v, want %d parts lost", name, i, p, err, lost)
			}
			if p, err := c.AddBytes(slices.Concat(sealed[0], sealed[i])); err != nil || !p.Done {
				t.Errorf("%s in symbol %d, read later: %+v, %v", name, i, p, err)
			}
		}
	}

	// of a code read in part the symbols that did read count, joined
	for mask := range 1 << (len(sealed) - 1) {
		partly, want := bytes.Clone(sealed[0]), partsIn(sealed, 0)
		parts, part := []Parts{{0, partsIn(sealed, 0)}}, uint32(partsIn(sealed, 0))
		for i := 1; i < len(sealed); i++ {
			if mask>>(i-1)&1 != 0 {
				partly = append(partly, sealed[i]...)
				want += partsIn(sealed, i)
				parts = append(parts, Parts{part, partsIn(sealed, i)})
			}
			part += uint32(partsIn(sealed, i))
		}
		if p, err := NewCollector(Limits{}).AddBytes(partly); err != nil || p.Have != want {
			t.Fatalf("symbols %b: %+v, %v, want %d parts", mask, p, err, want)
		}
		if got := FrameParts(partly); !slices.Equal(got, parts) {
			t.Fatalf("symbols %b: FrameParts = %v, want %v", mask, got, parts)
		}
	}
}

// Behind a damaged symbol others may be missing, of which nothing is there.
func TestMissingSymbolsBehindADamagedOne(t *testing.T) {
	symbols := []int{8, 8, 8, 8, 8}
	_, codes := dockedCodes(t, noise(4000), symbols, 1)
	symbol := codes[0]
	for name, damage := range map[string]func([]byte){
		`one bit`: func(symbol []byte) { symbol[20] ^= 1 },
		`noise`:   func(symbol []byte) { rand.NewChaCha8([32]byte{8}).Read(symbol) },
	} {
		damaged := bytes.Clone(symbol[1])
		damage(damaged)
		for missing := range 3 {
			content := slices.Concat(symbol[0], damaged, slices.Concat(symbol[2+missing:]...))
			want := []Parts{{0, 8}}
			for i := 2 + missing; i < len(symbols); i++ {
				want = append(want, Parts{uint32(8 * i), 8})
			}
			if got := FrameParts(content); !slices.Equal(got, want) {
				t.Errorf("%s, %d missing: %v, want %v", name, missing, got, want)
			}
			if p, err := receiver(t, ReceiverOptions{}).Add(content, time.Now()); err != nil || p.New != 8*len(want) {
				t.Errorf("%s, %d missing: %+v, %v", name, missing, p.Progress, err)
			}
		}
	}
}

// A docked frame counts only behind the first frame of its own code.
func TestDockedFrameNeedsItsCode(t *testing.T) {
	_, ours := dockedCode(t, `ours.bin`, noise(1000))
	_, theirs := dockedCode(t, `theirs.bin`, noise(900))
	if _, err := OpenFrame(ours[1]); !errors.Is(err, ErrFrameChecksum) {
		t.Errorf("a docked frame alone: %v", err)
	}
	p, err := NewCollector(Limits{}).AddBytes(slices.Concat(theirs[0], ours[1]))
	if want := partsIn(theirs, 0); err != nil || p.Have != want {
		t.Errorf("another code's docked frame: %+v, %v, want %d parts", p, err, want)
	}
}

// Content made to look like the start of a frame everywhere ends in an
// error and not in a panic or endless work.
func TestHostileContent(t *testing.T) {
	_, sealed := dockedCode(t, `f.bin`, noise(1000))
	for _, start := range [][]byte{magic, {0x80, 1}, {0x80, byte(partsIn(sealed, 0))}, {0xff, 0xff}} {
		content := bytes.Repeat(start, 1<<16)
		if p, err := NewCollector(Limits{}).AddBytes(content); !errors.Is(err, ErrFrameChecksum) {
			t.Errorf("content of nothing but %x: %+v, %v", start, p, err)
		}
		p, err := NewCollector(Limits{}).AddBytes(append(bytes.Clone(sealed[0]), content...))
		if want := partsIn(sealed, 0); err != nil || p.Have != want {
			t.Errorf("a frame before nothing but %x: %+v, %v, want %d parts", start, p, err, want)
		}
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for range 2000 {
		content := bytes.Join(sealed, nil)
		for range 1 + rng.IntN(30) {
			content[rng.IntN(len(content))] = byte(rng.Uint32())
		}
		NewCollector(Limits{}).AddBytes(content[:rng.IntN(len(content)+1)])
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

// Stored frames are sealed: one that was damaged is refused without a
// trace, and the others and the rest of the stream still give the file.
func TestStoredFramesSurviveDamage(t *testing.T) {
	data := noise(200 << 10)
	id, sealed := sealedStream(t, `f.bin`, data, barcodestream.WithFountain(3))
	c := NewCollector(Limits{})
	half := len(sealed) / 6 // of the four loops' worth of frames
	for _, frame := range sealed[:half] {
		if _, err := c.AddBytes(frame); err != nil {
			t.Fatal(err)
		}
	}
	stored := c.Frames(id)
	if len(stored) < 3 {
		t.Fatalf("%d frames, too few to damage one", len(stored))
	}
	stored[1][len(stored[1])/2] ^= 1
	stored[2] = stored[2][:len(stored[2])-3]
	restored := NewCollector(Limits{})
	refused := 0
	for _, frame := range stored {
		if _, err := restored.AddBytes(frame); err != nil {
			refused++
		}
	}
	if refused != 2 {
		t.Fatalf("%d frames refused, want the 2 damaged ones", refused)
	}
	for _, frame := range sealed[half:] {
		progress, err := restored.AddBytes(frame)
		if err != nil {
			t.Fatal(err)
		}
		if progress.Done {
			break
		}
	}
	if name, got, err := restored.FileByID(id); err != nil || name != `f.bin` || !bytes.Equal(got, data) {
		t.Fatalf("name %q, %d bytes, %v", name, len(got), err)
	}
}
