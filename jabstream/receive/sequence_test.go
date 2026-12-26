package receive

import (
	"bytes"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/srlehn/serve/internal/barcodestream"
)

// dockedCodes encodes data as codes whose symbols hold the given numbers of
// parts, the first whole and the others docked.
func dockedCodes(t *testing.T, data []byte, symbols []int, codes int) (uint32, [][][]byte) {
	t.Helper()
	st, err := barcodestream.Encode(`f.bin`, data, barcodestream.WithFountain(100))
	if err != nil {
		t.Fatal(err)
	}
	part := uint64(0)
	sealed := make([][][]byte, codes)
	for i := range sealed {
		first := part
		for _, n := range symbols {
			raw := st.Frame(part, n)
			if part == first {
				raw = Seal(raw)
			} else {
				raw = SealDocked(raw, int(part-first))
			}
			sealed[i] = append(sealed[i], raw)
			part += uint64(n)
		}
	}
	return st.FileID(), sealed
}

// symbolsOf returns the parts of the symbols of a code, as FrameParts does.
func symbolsOf(code int, symbols []int, want ...int) []Parts {
	first := 0
	for _, n := range symbols {
		first += code * n
	}
	var parts []Parts
	for i, n := range symbols {
		if slices.Contains(want, i) {
			parts = append(parts, Parts{uint32(first), n})
		}
		first += n
	}
	return parts
}

func TestSequence(t *testing.T) {
	symbols := []int{5, 9, 9, 7}
	_, codes := dockedCodes(t, noise(4000), symbols, codesAfter+20)
	_, others := dockedCodes(t, noise(3999), symbols, 3)
	_, larger := dockedCodes(t, noise(4000), []int{6, 11, 8}, 40)
	whole := func(code [][]byte) []byte { return slices.Concat(code...) }
	const at = 10
	damaged := bytes.Clone(codes[at+1][1])
	damaged[20] ^= 1

	for _, tt := range []struct {
		name    string
		before  [][]byte // contents read before
		content []byte
		want    []Parts
	}{
		{`nothing read before`, nil, whole(codes[at][1:]), nil},
		{`the same code`, [][]byte{whole(codes[at])}, whole(codes[at][1:]), symbolsOf(at, symbols, 1, 2, 3)},
		{`the next code`, [][]byte{whole(codes[at])}, whole(codes[at+1][1:]), symbolsOf(at+1, symbols, 1, 2, 3)},
		{`an earlier code`, [][]byte{whole(codes[at])}, whole(codes[at-codesBefore][1:]), symbolsOf(at-codesBefore, symbols, 1, 2, 3)},
		{`the last code tried`, [][]byte{whole(codes[at])}, codes[at+codesAfter][3], symbolsOf(at+codesAfter, symbols, 3)},
		{`a code too far away`, [][]byte{whole(codes[at])}, codes[at+codesAfter+1][3], nil},
		{`two codes`, [][]byte{whole(codes[at])},
			slices.Concat(codes[at+2][1], codes[at+1][3]),
			append(symbolsOf(at+2, symbols, 1), symbolsOf(at+1, symbols, 3)...)},
		{`the primary of one of two codes`, [][]byte{whole(codes[at])},
			slices.Concat(codes[at+1][0], codes[at+2][1], codes[at+1][2]),
			slices.Concat(symbolsOf(at+1, symbols, 0), symbolsOf(at+2, symbols, 1), symbolsOf(at+1, symbols, 2))},
		{`behind a damaged symbol`, [][]byte{whole(codes[at])},
			slices.Concat(damaged, make([]byte, 5), codes[at+1][2], codes[at+1][3]), symbolsOf(at+1, symbols, 2, 3)},
		{`after codes read in part`, [][]byte{slices.Concat(codes[at][0], codes[at][2]), slices.Concat(codes[at+1][0], codes[at+1][3])},
			whole(codes[at+2][2:]), symbolsOf(at+2, symbols, 2, 3)},
		{`after codes without a primary`, [][]byte{whole(codes[0]), codes[codesAfter][2]},
			codes[codesAfter+at][1], symbolsOf(codesAfter+at, symbols, 1)},
		{`with the last symbol out of the picture`, [][]byte{whole(codes[at][:3]), whole(codes[at+3][:3]), whole(codes[at+5][:3])},
			whole(codes[at+6][1:3]), symbolsOf(at+6, symbols, 1, 2)},
		{`with the last symbol out of the picture and every second code`, [][]byte{whole(codes[at][:3]), whole(codes[at+2][:3])},
			codes[at+3][1], symbolsOf(at+3, symbols, 1)},
		{`with most symbols out of the picture and every second code`, [][]byte{whole(codes[at][:2]), whole(codes[at+2][:2])},
			codes[at+3][1], symbolsOf(at+3, symbols, 1)},
		{`another stream`, [][]byte{whole(codes[at])}, whole(others[1][1:]), nil},
		{`after a change of stream`, [][]byte{whole(codes[at]), whole(others[0])}, whole(others[1][1:]), symbolsOf(1, symbols, 1, 2, 3)},
		{`after a change of size`, [][]byte{whole(codes[at]), whole(larger[at])},
			whole(larger[at+1][1:]), symbolsOf(at+1, []int{6, 11, 8}, 1, 2)},
		{`text`, [][]byte{whole(codes[at])}, []byte(`https://example.org/a/longer/address`), nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var s Sequence
			for _, content := range tt.before {
				s.Complete(content)
			}
			kept := bytes.Clone(tt.content)
			got := s.Complete(tt.content)
			if parts := FrameParts(got); !slices.Equal(parts, tt.want) {
				t.Errorf("parts = %v, want %v", parts, tt.want)
			}
			if !bytes.Equal(tt.content, kept) || tt.want == nil && !bytes.Equal(got, kept) {
				t.Error("the content was changed")
			}
		})
	}
}

// A receiver that sees a primary only once gets the file from docked symbols.
func TestReceiverWithoutPrimaries(t *testing.T) {
	data := noise(4000)
	id, codes := dockedCodes(t, data, []int{5, 9, 9, 7}, 60)
	r := receiver(t, ReceiverOptions{})
	if _, err := r.Add(slices.Concat(codes[1][1:]...), time.Now()); err != ErrFrameChecksum {
		t.Errorf("docked symbols of an unknown stream: %v", err)
	}
	update := add(t, r, [][]byte{slices.Concat(codes[0]...)})
	for i := 1; i < len(codes) && update.File == nil; i++ {
		// the display changes from one code to the next, from the top down
		update = add(t, r, [][]byte{slices.Concat(codes[i][1], codes[i-1][3])})
		if update.FileID != id || len(update.Parts) != 2 {
			t.Fatalf("code %d: %+v", i, update)
		}
	}
	if update.File == nil || !bytes.Equal(update.File.Data, data) {
		t.Errorf("no file: %+v", update.Progress)
	}
}

func TestSequenceHostileContent(t *testing.T) {
	symbols := []int{5, 9, 9, 7}
	_, codes := dockedCodes(t, noise(4000), symbols, 4)
	rng := rand.New(rand.NewPCG(3, 4))
	var s Sequence
	for _, content := range [][]byte{nil, {0x80}, Seal([]byte(`qS`)), Seal(nil), Seal(make([]byte, 40))} {
		if got := s.Complete(content); !bytes.Equal(got, content) {
			t.Errorf("%x became %x", content, got)
		}
	}
	for range 2000 {
		s.Complete(slices.Concat(codes[0]...))
		content := slices.Concat(codes[1+rng.IntN(3)][rng.IntN(4):]...)
		for range 1 + rng.IntN(30) {
			content[rng.IntN(len(content))] = byte(rng.Uint32())
		}
		s.Complete(content[:rng.IntN(len(content)+1)])
	}
	// every place looks like the start of a frame that a code has
	content := bytes.Repeat([]byte{0x80, 5}, 1<<16)
	if got := s.Complete(content); !bytes.Equal(got, content) {
		t.Error("content of nothing but starts was completed")
	}
}

func BenchmarkSequence(b *testing.B) {
	st, err := barcodestream.Encode(`f.bin`, noise(1<<20), barcodestream.WithFountain(100))
	if err != nil {
		b.Fatal(err)
	}
	const symbols, parts = 9, 220
	code := func(n uint64) []byte {
		first := n * symbols * parts
		content := Seal(st.Frame(first, parts))
		for i := uint64(1); i < symbols; i++ {
			content = append(content, SealDocked(st.Frame(first+i*parts, parts), int(i*parts))...)
		}
		return content
	}
	known, far := code(0), code(codesAfter + 1)[headerLen+parts*PartLen+SealLen:]
	for name, content := range map[string][]byte{`whole`: known, `none of the codes near`: far} {
		b.Run(name, func(b *testing.B) {
			var s Sequence
			s.Complete(known)
			for b.Loop() {
				s.Complete(content)
			}
		})
	}
}
