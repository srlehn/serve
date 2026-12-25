package runfile

import (
	"bytes"
	"strings"
	"testing"
)

func TestSeed(t *testing.T) {
	seed := Seed{1, 2, 3}
	parsed, err := ParseSeed(seed.String())
	if err != nil || parsed != seed {
		t.Fatalf("%v, %v", parsed, err)
	}
	file, err := parsed.Bytes(1000)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := seed.Bytes(1000); len(file) != 1000 || !bytes.Equal(file, again) {
		t.Error("one seed made two files")
	}
	if other, _ := (Seed{1, 2, 4}).Bytes(1000); bytes.Equal(file, other) {
		t.Error("two seeds made one file")
	}
	for _, text := range []string{``, `12`, strings.Repeat(`1`, 63), strings.Repeat(`1`, 66), strings.Repeat(`x`, 64)} {
		if _, err := ParseSeed(text); err == nil {
			t.Errorf("%q is taken for a seed", text)
		}
	}
	for _, size := range []int{-1, maxSize + 1} {
		if _, err := seed.Bytes(size); err == nil {
			t.Errorf("made a file of %d bytes", size)
		}
	}
}
