//go:build jabcode_non_iso_encode

package jabstream

import (
	"image"
	"maps"
	"slices"
	"testing"
)

func TestHighColorStreamDecode(t *testing.T) {
	for _, tt := range []struct {
		name string
		plan Plan
	}{
		{`64 colors, docked`, Plan{Colors: 64, Area: image.Pt(86, 66)}},
		{`256 colors, docked`, Plan{Colors: 256, Area: image.Pt(86, 66)}},
		{`128 colors, one symbol`, Plan{Colors: 128, Area: image.Pt(58, 30), Single: true}},
	} {
		t.Run(tt.name, func(t *testing.T) { decodeLoop(t, Options{Plan: tt.plan, ModulePx: 6}) })
	}
}

func TestDefaultECCByColors(t *testing.T) {
	want := map[int]int{4: 3, 8: 3, 16: 3, 32: 3, 64: 3, 128: 4, 256: 4}
	if got := DefaultECC(); !maps.Equal(got, want) {
		t.Errorf("DefaultECC = %v, want %v", got, want)
	}
	for colors, level := range want {
		for _, set := range []int{0, 2} {
			st, err := Encode(`f.bin`, []byte(`payload`), &Options{Plan: Plan{Colors: colors, ECC: set}})
			if err != nil {
				t.Fatal(err)
			}
			if set != 0 {
				level = set
			}
			if got := st.Options().Plan.ECC; got != level {
				t.Errorf("%d colors, ECC %d set: a stream at ECC %d, want %d", colors, set, got, level)
			}
		}
	}
}

func TestHighColorSupported(t *testing.T) {
	if got := SupportedColors(); !slices.Equal(got, []int{4, 8, 16, 32, 64, 128, 256}) {
		t.Fatalf("SupportedColors = %v", got)
	}
	for _, tt := range []struct {
		plan Plan
		want int
	}{
		// per mode at version 20 and the stream's default ECC, minus 4
		// envelope bytes
		{Plan{Colors: 16, Version: 20}, 2511},
		{Plan{Colors: 32, Version: 20}, 3131},
		{Plan{Colors: 64, Version: 20}, 3733},
		{Plan{Colors: 128, Version: 20}, 3920},
		{Plan{Colors: 256, Version: 20}, 4482},
		{Plan{Colors: 32, Version: 8}, 763},
	} {
		if got := Capacity(tt.plan); got != tt.want {
			t.Errorf("Capacity(%+v) = %d, want %d", tt.plan, got, tt.want)
		}
	}
}
