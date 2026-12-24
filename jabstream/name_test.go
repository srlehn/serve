package jabstream

import (
	"image"
	"math"
	"math/rand"
	"testing"

	"github.com/srlehn/serve/jabstream/receive"
)

// A code that fills a screen with docked symbols brings the file's name in
// its first few, also to a receiver that starts late or misses every other.
func TestNameComesEarly(t *testing.T) {
	data := make([]byte, 4<<20)
	rand.New(rand.NewSource(41)).Read(data)
	const name = "2026-12-24 holiday pictures.tar.zst"
	for _, off := range []bool{false, true} {
		stream, err := Encode(name, data, &Options{Plan: Plan{Colors: 8, Area: image.Pt(270, 150)}, Fountain: true, Redundancy: math.MaxFloat64, NoEarlyName: off})
		if err != nil {
			t.Fatal(err)
		}
		for _, every := range []int{1, 2, 3} {
			collector := receive.NewCollector(receive.Limits{})
			shown, codes, read := 0, 0, 0
			for _, sealed := range stream.FrameBytesFrom(12345) {
				if codes++; codes%every != 0 {
					continue
				}
				progress, err := collector.AddBytes(sealed)
				if err != nil {
					t.Fatal(err)
				}
				read++
				if progress.Name != "" {
					if shown = read; progress.Name != name || progress.Size != int64(len(data)) {
						t.Errorf("%+v", progress)
					}
				}
				if shown > 0 || read == 20 {
					break
				}
			}
			t.Logf("off %t, every %d. code: the name after %d codes read, of %d parts each", off, every, shown, stream.PartsPerFrame())
			// which pieces the codes read hold depends on how many parts the
			// encoder fits into one, so that the limit leaves some room
			if off != (shown == 0) || shown > 15 {
				t.Errorf("off %t, every %d. code: the name after %d codes read", off, every, shown)
			}
		}
	}
}
