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

// Only a fountain stream goes faster than a receiver may read: the
// others need every frame.
func TestDefaultFPSByColors(t *testing.T) {
	want := map[int]float64{4: 15, 8: 20, 16: 15, 32: 15, 64: 10, 128: 10, 256: 10}
	if got := DefaultFPS(false); !maps.Equal(got, want) {
		t.Errorf("DefaultFPS = %v, want %v", got, want)
	}
	docked := maps.Clone(want)
	docked[8] = 30
	if got := DefaultFPS(true); !maps.Equal(got, docked) {
		t.Errorf("DefaultFPS with docked symbols = %v, want %v", got, docked)
	}
	for _, tt := range []struct {
		plan Plan
		want float64
	}{
		{Plan{}, 20},
		{Plan{Area: image.Pt(86, 66)}, 30},
		{Plan{Area: image.Pt(86, 66), Single: true}, 20},
		{Plan{Area: image.Pt(62, 62)}, 20}, // too small for more than one
		{Plan{Area: image.Pt(63, 45)}, 30},
	} {
		symbols := 1
		if tt.plan.Area != (image.Point{}) {
			positions, _, err := fillArea(tt.plan.Area, tt.plan.Single)
			if err != nil {
				t.Fatal(err)
			}
			symbols = len(positions)
		}
		if (symbols > 1) != (tt.want == 30) {
			t.Errorf("%+v has %d symbols", tt.plan, symbols)
		}
		if st, err := Encode(`f.bin`, []byte(`payload`), &Options{Plan: tt.plan, Fountain: true}); err != nil || st.Options().FPS != tt.want {
			t.Errorf("%+v: %v frames a second, %v, want %v", tt.plan, st.Options().FPS, err, tt.want)
		}
	}
	for colors, fps := range want {
		for _, tt := range []struct {
			opt  Options
			want float64
		}{
			{Options{Fountain: true}, fps},
			{Options{Fountain: true, FPS: 12}, 12},
			{Options{}, 5},
		} {
			tt.opt.Plan.Colors = colors
			st, err := Encode(`f.bin`, []byte(`payload`), &tt.opt)
			if err != nil {
				t.Fatal(err)
			}
			if got := st.FPS(); got != tt.want {
				t.Errorf("%d colors, fountain %t, FPS %g set: %g a second, want %g", colors, tt.opt.Fountain, tt.opt.FPS, got, tt.want)
			}
		}
	}
}

func TestDefaultECCByColors(t *testing.T) {
	want := map[int]int{4: 3, 8: 1, 16: 1, 32: 3, 64: 3, 128: 4, 256: 4}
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
		{Plan{Colors: 16, Version: 20}, 2826},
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
