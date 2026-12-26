package barcodestream

import (
	"bytes"
	"math"
	"math/rand"
	"strings"
	"testing"
)

const testInfoName = "a longer name of a file, für dich.tar.zst"

func infoStream(t *testing.T, name string, data []byte, options ...Option) *Stream {
	t.Helper()
	stream, err := Encode(name, data, append(options, WithFountain(math.MaxFloat64))...)
	if err != nil {
		t.Fatal(err)
	}
	return stream
}

// A receiver knows the name after a few codes, whichever it reads: one that
// comes back to the code at a steady interval must not miss the same piece
// for ever.
func TestEarlyName(t *testing.T) {
	data := make([]byte, 2<<20)
	rand.New(rand.NewSource(31)).Read(data)
	stream := infoStream(t, testInfoName, data, WithEarlyName())
	const perCode = infoStride // one piece in each code
	for every := uint64(1); every <= 16; every++ {
		for start := range uint64(3) {
			collector := NewCollector(Limits{})
			read, missed := 0, -1
			for ; read < 200; read++ {
				progress, err := collector.AddBytes(stream.Frame((start+uint64(read)*every)*perCode, perCode))
				if err != nil {
					t.Fatal(err)
				}
				if progress.Name != "" {
					if progress.Name != testInfoName || progress.Size != int64(len(data)) || progress.Done {
						t.Fatalf("%+v", progress)
					}
					missed = read + 1 - len(stream.info)
					break
				}
			}
			if missed < 0 || every == 1 && missed > len(stream.info) {
				t.Errorf("every %d. code from %d: %d codes beyond the %d pieces", every, start, missed, len(stream.info))
			}
		}
	}
}

// The name takes the place of coded parts and changes no other, so a sender
// may add it or leave it out while a receiver collects.
func TestEarlyNameChangesWithinATransfer(t *testing.T) {
	data := make([]byte, 100<<10)
	rand.New(rand.NewSource(32)).Read(data)
	with, without := infoStream(t, "f.bin", data, WithEarlyName()), infoStream(t, "f.bin", data)
	if with.FileID() != without.FileID() {
		t.Fatal("two streams of one file")
	}
	for _, order := range [][]*Stream{{with, without}, {without, with}} {
		collector := NewCollector(Limits{})
		var last Progress
		for n := 0; !last.Done; n++ {
			progress, err := collector.AddBytes(order[n/10%2].Frame(uint64(n)*235, 235))
			if err != nil {
				t.Fatal(err)
			}
			if progress.Have < last.Have || n > 100 {
				t.Fatalf("%+v after %+v", progress, last)
			}
			last = progress
		}
		if last.Name != "f.bin" || last.Size != int64(len(data)) {
			t.Errorf("%+v", last)
		}
		if name, got, err := collector.FileByID(last.FileID); err != nil || name != "f.bin" || !bytes.Equal(got, data) {
			t.Errorf("%q, %d bytes, %v", name, len(got), err)
		}
	}
}

// A stream that gets the name later, or loses it, is the one that was coded so
// from the start, also in a loop that the name makes too short.
func TestEarlyNameOfACodedStream(t *testing.T) {
	data := make([]byte, 100<<10)
	rand.New(rand.NewSource(34)).Read(data)
	for _, redundancy := range []float64{1, 2, math.MaxFloat64} {
		coded := map[bool]*Stream{}
		for _, early := range []bool{false, true} {
			options := []Option{WithFountain(redundancy)}
			if early {
				options = append(options, WithEarlyName())
			}
			var err error
			if coded[early], err = Encode("f.bin", data, options...); err != nil {
				t.Fatal(err)
			}
		}
		for early, stream := range coded {
			changed, err := stream.EarlyName(!early)
			if err != nil {
				t.Fatal(err)
			}
			want := coded[!early]
			if changed.loop < want.loop {
				t.Errorf("redundancy %g, name %v: a loop of %d parts, want %d", redundancy, !early, changed.loop, want.loop)
			}
			for _, part := range []uint64{0, infoStride - 1, infoStride} {
				if !bytes.Equal(changed.Frame(part, 3), want.Frame(part, 3)) {
					t.Errorf("redundancy %g, name %v: the frame of part %d differs", redundancy, !early, part)
				}
			}
			if early != (stream.info != nil) {
				t.Error("the stream itself has changed")
			}
		}
	}
}

// The same parts of a stream with the name and of one without it are not the
// same frame.
func TestEarlyNameInTheSameParts(t *testing.T) {
	data := make([]byte, 100<<10)
	rand.New(rand.NewSource(33)).Read(data)
	with, without := infoStream(t, "f.bin", data, WithEarlyName()), infoStream(t, "f.bin", data)
	const part = infoStride - 1
	collector := NewCollector(Limits{})
	if _, err := collector.AddBytes(with.Frame(part, 1)); err != nil {
		t.Fatal(err)
	}
	if progress, err := collector.AddBytes(without.Frame(part, 1)); err != nil || progress.New != 1 {
		t.Errorf("the coded part after the name: %+v, %v", progress, err)
	}
	collector = NewCollector(Limits{})
	var progress Progress
	for _, stream := range []*Stream{without, with} {
		for i := range uint64(maxInfoPieces) {
			var err error
			if progress, err = collector.AddBytes(stream.Frame(i*infoStride+part, 1)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if progress.Name != "f.bin" {
		t.Errorf("the name after the coded parts: %+v", progress)
	}
}

func TestEarlyNameIsOptional(t *testing.T) {
	for name, want := range map[string]bool{
		"":                         false,
		"a":                        true,
		strings.Repeat("x", 255):   true,
		strings.Repeat("x", 256):   false,
		"not UTF-8 \xff":           false,
		strings.Repeat("ü", 127):   true,
		"two\nlines and a \x00 .b": true,
	} {
		stream := infoStream(t, name, []byte("data"), WithEarlyName())
		if got := stream.flags&flagInfo != 0; got != want {
			t.Errorf("a name of %d bytes: %t", len(name), got)
		}
		collector := NewCollector(Limits{})
		var progress Progress
		for i := range uint64(maxInfoPieces) {
			// the file is complete long before, so only the pieces are given
			frame := stream.Frame(i*infoStride+infoStride-1, 1)
			if stream.flags&flagInfo == 0 {
				break
			}
			var err error
			if progress, err = collector.AddBytes(frame); err != nil {
				t.Fatal(err)
			}
		}
		if want && (progress.Name != name || progress.Size != 4) {
			t.Errorf("%q: %+v", name, progress)
		}
	}
	sequential, err := Encode("f.bin", make([]byte, 100), WithEarlyName())
	if err != nil || sequential.flags&flagInfo != 0 {
		t.Errorf("a sequential stream has flags %b, %v", sequential.flags, err)
	}
}

// What a stream says of its name is as untrusted as the rest of it.
func TestMalformedEarlyNameIsIgnored(t *testing.T) {
	r := rand.New(rand.NewSource(33))
	for _, first := range [][]byte{
		{0, 0, 5},                      // no name
		{0, 0xff, 0xff, 0xff, 0xff, 1}, // longer than any
		{0, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
		{0, 2, 0xff, 0xff, 1},      // no UTF-8
		{maxInfoPieces, 1, 'a', 1}, // past the last piece
		{0xff, 1, 'a', 1},
	} {
		var info fileInfo
		info.add(append(first, make([]byte, PartLen-len(first))...))
		if info.name != "" || info.size != 0 {
			t.Errorf("%v gives %q, %d", first, info.name, info.size)
		}
	}
	for range 2000 {
		var info fileInfo
		for range 100 {
			part := make([]byte, PartLen)
			r.Read(part)
			part[0] %= maxInfoPieces + 1
			if part[0] == 0 {
				part[1] = byte(r.Intn(256))
				part[2] = byte(r.Intn(3))
			}
			info.add(part)
		}
		if len(info.name) > maxInfoName || info.size < 0 {
			t.Fatalf("%q, %d", info.name, info.size)
		}
	}
}
