package jabstream

import (
	"bytes"
	"image"
	"image/color"
	"math"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/srlehn/serve/jabstream/receive"
)

// smallPlan keeps jab encoding cheap in tests.
var smallPlan = Plan{Colors: 8, Version: 8}

func TestCapacity(t *testing.T) {
	for _, tt := range []struct {
		plan Plan
		want int
	}{
		{Plan{Colors: 8, Version: 20}, 1886}, // measured default, minus 4 envelope bytes
		{Plan{Colors: 4, Version: 20}, 1254},
		{Plan{Colors: 8, Version: 8}, 466},
		{Plan{Colors: 4, Version: 1}, 39},
		{Plan{}, 0},                       // no defaults outside Encode
		{Plan{Colors: 3, Version: 20}, 0}, // not a supported color count in any build
		{Plan{Colors: 5, Version: 20}, 0},
		{Plan{Colors: 8, Version: 33}, 0},
		{Plan{Colors: 8, Version: -1}, 0},
	} {
		if got := Capacity(tt.plan); got != tt.want {
			t.Errorf("Capacity(%+v) = %d, want %d", tt.plan, got, tt.want)
		}
	}
}

func TestFrameIDMatchesStream(t *testing.T) {
	st, err := Encode(`f.bin`, []byte(`payload`), &Options{Plan: smallPlan})
	if err != nil {
		t.Fatal(err)
	}
	for sealed := range st.FrameBytes() {
		id, ok := receive.FrameID(sealed)
		if !ok || id != st.FileID() {
			t.Fatalf("FrameID = %08x/%t, want %08x/true", id, ok, st.FileID())
		}
	}
}

func TestAllByteValuesRoundTrip(t *testing.T) {
	data := make([]byte, 0, 1024)
	for range 4 {
		for b := range 256 {
			data = append(data, byte(b))
		}
	}
	for _, fountain := range []bool{false, true} {
		st, err := Encode(`all-bytes.bin`, data, &Options{Plan: smallPlan, Fountain: fountain})
		if err != nil {
			t.Fatal(err)
		}
		c := receive.NewCollector(receive.Limits{})
		for sealed := range st.FrameBytes() {
			if _, err := c.AddBytes(sealed); err != nil {
				t.Fatal(err)
			}
		}
		if !c.Done() {
			t.Fatalf("fountain=%t: stream incomplete after full loop", fountain)
		}
		name, got, err := c.FileByID(st.FileID())
		if err != nil {
			t.Fatal(err)
		}
		if name != `all-bytes.bin` || !bytes.Equal(got, data) {
			t.Fatalf("fountain=%t: round-trip mismatch: name %q, %d bytes", fountain, name, len(got))
		}
	}
}

func TestFrameSizesRespectCapacity(t *testing.T) {
	capacity := Capacity(smallPlan)
	st, err := Encode(`f.bin`, bytes.Repeat([]byte{0x33}, 4096), &Options{Plan: smallPlan})
	if err != nil {
		t.Fatal(err)
	}
	// qS header, one payload byte, and the seal
	const minSealedLen = 11 + 1 + receive.SealLen
	for sealed := range st.FrameBytes() {
		if len(sealed) < minSealedLen || len(sealed) > capacity+receive.SealLen {
			t.Fatalf("sealed frame length %d outside [%d,%d]", len(sealed), minSealedLen, capacity+receive.SealLen)
		}
	}
}

func TestRenderedGeometryIsStable(t *testing.T) {
	data := make([]byte, 1200)
	rand.NewChaCha8([32]byte{2}).Read(data)
	st, err := Encode(`f.bin`, data,
		&Options{Plan: smallPlan, ModulePx: 2, MarginModules: 3})
	if err != nil {
		t.Fatal(err)
	}
	if st.NumFrames() < 2 {
		t.Fatalf("want at least 2 frames, got %d", st.NumFrames())
	}
	// version 8 is a 49-module square: 49*2px + 2*3 margin modules
	want := image.Pt(49*2+2*3*2, 49*2+2*3*2)
	if got := st.ImageDimensions(); got != want {
		t.Fatalf("ImageDimensions = %v, want %v", got, want)
	}
	frames := 0
	for img, err := range st.Frames() {
		if err != nil {
			t.Fatal(err)
		}
		if got := img.Bounds().Size(); got != want {
			t.Fatalf("frame %d size = %v, want %v", frames, got, want)
		}
		r, g, b, _ := img.At(0, 0).RGBA()
		if want := color.White; r != 0xffff || g != 0xffff || b != 0xffff {
			t.Fatalf("frame %d margin corner = %v, want %v", frames, img.At(0, 0), want)
		}
		frames++
	}
	if frames != st.NumFrames() {
		t.Fatalf("rendered %d frames, want %d", frames, st.NumFrames())
	}
}

func TestRenderingHonorsCancellation(t *testing.T) {
	st, err := Encode(`f.bin`, bytes.Repeat([]byte{0x77}, 4096), &Options{Plan: smallPlan})
	if err != nil {
		t.Fatal(err)
	}
	yields := 0
	st.Frames()(func(img image.Image, err error) bool {
		if err != nil {
			t.Fatal(err)
		}
		yields++
		return false
	})
	if yields != 1 {
		t.Fatalf("iterator yielded %d frames after cancellation, want 1", yields)
	}
}

func TestFrameCountOverflow(t *testing.T) {
	plan := Plan{Colors: 4, Version: 1}
	per := Capacity(plan) - 11 // qS header
	// incompressible data guarantees the stored container needs more
	// than 65535 frames
	data := make([]byte, per*(math.MaxUint16+1))
	r := rand.NewChaCha8([32]byte{1})
	r.Read(data)
	if _, err := Encode(`big.bin`, data, &Options{Plan: plan}); err == nil ||
		!strings.Contains(err.Error(), `exceed`) {
		t.Fatalf("oversized stream err = %v", err)
	}
}

func TestOptionsAreResolved(t *testing.T) {
	st, err := Encode(`f.bin`, []byte(`payload`), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := Options{Plan: Plan{Colors: 8, Version: 20, ECC: 3}, ModulePx: 8, MarginModules: 2, FPS: 2, Redundancy: 2}
	if got := st.Options(); got != want {
		t.Errorf("default options = %+v, want %+v", got, want)
	}

	chosen := Options{Plan: Plan{Colors: 4, Version: 8, ECC: 6}, ModulePx: 3, MarginModules: 1, FPS: 4, Redundancy: 3, Fountain: true}
	st, err = Encode(`f.bin`, []byte(`payload`), &chosen)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Options(); got != chosen {
		t.Errorf("chosen options = %+v, want %+v", got, chosen)
	}
}

func TestOptionValidation(t *testing.T) {
	for _, tt := range []struct {
		name string
		opt  Options
	}{
		{`three colors`, Options{Plan: Plan{Colors: 3, Version: 8}}},
		{`five colors`, Options{Plan: Plan{Colors: 5, Version: 8}}},
		{`version too large`, Options{Plan: Plan{Colors: 8, Version: 33}}},
		{`negative version`, Options{Plan: Plan{Colors: 8, Version: -1}}},
		{`ECC too large`, Options{Plan: Plan{Version: 8, ECC: 11}}},
		{`negative ECC`, Options{Plan: Plan{Version: 8, ECC: -1}}},
		{`symbol too small for a frame`, Options{Plan: Plan{Version: 1, ECC: 10}}},
		{`negative module size`, Options{ModulePx: -1}},
		{`negative margin`, Options{MarginModules: -1}},
		{`zero fps`, Options{FPS: -1}},
		{`nan fps`, Options{FPS: math.NaN()}},
		{`excess fps`, Options{FPS: 1001}},
		{`fountain redundancy below one`, Options{Fountain: true, Redundancy: 0.5}},
		{`fountain nan redundancy`, Options{Fountain: true, Redundancy: math.NaN()}},
	} {
		if _, err := Encode(`f.bin`, []byte(`x`), &tt.opt); err == nil {
			t.Errorf("%s: invalid options accepted", tt.name)
		}
	}
	if _, err := Encode(`f.bin`, []byte(`x`), nil); err != nil {
		t.Errorf("nil options rejected: %v", err)
	}
}
