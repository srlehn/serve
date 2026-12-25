package jabstream

import (
	"bytes"
	"image"
	"image/color"
	"math"
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/srlehn/serve/internal/barcodestream"
	"github.com/srlehn/serve/jabstream/receive"
)

// smallPlan keeps jab encoding cheap in tests.
var smallPlan = Plan{Colors: 8, Version: 8}

func TestCapacity(t *testing.T) {
	for _, tt := range []struct {
		plan Plan
		want int
	}{
		{Plan{Colors: 8, Version: 20}, 2119}, // measured default, minus 4 envelope bytes
		{Plan{Colors: 4, Version: 20}, 1254},
		{Plan{Colors: 8, Version: 8}, 521},
		{Plan{Colors: 4, Version: 1}, 39},
		{Plan{}, 2119},                    // the defaults, as in Encode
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

// The default rate is that of the plan, also after a change of plan.
func TestWithPlanKeepsOnlyAChosenRate(t *testing.T) {
	data := make([]byte, 9000)
	rand.NewChaCha8([32]byte{}).Read(data)
	single, docked := Plan{Colors: 8}, Plan{Colors: 8, Area: image.Pt(216, 300)}
	for _, test := range []struct{ chosen, single, docked float64 }{
		{0, DefaultFPS(false)[8], DefaultFPS(true)[8]},
		{12, 12, 12},
	} {
		first, err := Encode(`f.bin`, data, &Options{Plan: single, Fountain: true, Still: true, FPS: test.chosen})
		if err != nil {
			t.Fatal(err)
		}
		second, err := first.WithPlan(docked)
		if err != nil {
			t.Fatal(err)
		}
		third, err := second.WithPlan(single)
		if err != nil {
			t.Fatal(err)
		}
		if first.FPS() != test.single || second.FPS() != test.docked || third.FPS() != test.single {
			t.Errorf("with %g chosen the rates are %g, %g and %g", test.chosen, first.FPS(), second.FPS(), third.FPS())
		}
	}
}

// A sender that changes plan mid-transfer goes on after the last part
// it sent, and the receiver finishes the file from both plans' frames.
func TestWithPlanGoesOnWithTheSameMessage(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	data := make([]byte, 4000)
	for i := range data {
		data[i] = byte(rng.Uint32())
	}
	first, err := Encode(`f.bin`, data, &Options{Plan: smallPlan, Fountain: true, ModulePx: 3})
	if err != nil {
		t.Fatal(err)
	}
	second, err := first.WithPlan(Plan{Colors: 4, Version: 10, ECC: 5})
	if err != nil {
		t.Fatal(err)
	}
	if second.FileID() != first.FileID() {
		t.Errorf("file ID changed from %08x to %08x", first.FileID(), second.FileID())
	}
	want := first.Options()
	want.Plan = Plan{Colors: 4, Version: 10, ECC: 5}
	want.FPS = DefaultFPS(false)[4]
	if got := second.Options(); !reflect.DeepEqual(got, want) {
		t.Errorf("options = %+v, want %+v", got, want)
	}
	if got := first.Options().Plan.Colors; got != smallPlan.Colors {
		t.Errorf("the first stream's colors changed to %d", got)
	}

	c := receive.NewCollector(receive.Limits{})
	add := func(sealed []byte) {
		if _, err := c.AddBytes(sealed); err != nil {
			t.Fatal(err)
		}
	}
	var next uint64
	for part, sealed := range first.FrameBytesFrom(0) {
		add(sealed)
		next = part + uint64(first.PartsPerFrame())
		if next >= uint64(len(data)/barcodestream.PartLen/2) {
			break
		}
	}
	if c.Done() {
		t.Fatal("the first plan's frames alone finished the file")
	}
	for _, sealed := range second.FrameBytesFrom(next) {
		add(sealed)
		if c.Done() {
			break
		}
	}
	if _, got, err := c.FileByID(first.FileID()); err != nil || !bytes.Equal(got, data) {
		t.Errorf("file from both plans: %d bytes, %v", len(got), err)
	}

	if _, err := first.WithPlan(Plan{Colors: 5}); err == nil {
		t.Error("an unsupported color count was accepted")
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

// A loop of docked codes holds every part once from wherever it starts,
// also where a code would run over the end of the loop.
func TestDockedCodesRotateTheLoop(t *testing.T) {
	data := make([]byte, 3000)
	rand.NewChaCha8([32]byte{6}).Read(data)
	for _, fountain := range []bool{false, true} {
		st, err := Encode(`f.bin`, data, &Options{Plan: Plan{Area: image.Pt(86, 66)}, Fountain: fountain, Redundancy: 2})
		if err != nil {
			t.Fatal(err)
		}
		loop := st.core.LoopParts()
		if loop <= uint64(st.PartsPerFrame()) {
			t.Fatalf("the loop of %d parts fits one code of %d", loop, st.PartsPerFrame())
		}
		for _, first := range []uint64{0, 1, loop / 2, loop - 1, loop, loop + 5} {
			c := receive.NewCollector(receive.Limits{})
			next := first % loop
			sent := uint64(0)
			for f := range st.frames(first) {
				if f.part != next {
					t.Fatalf("fountain=%t, from %d: a code starts at part %d, want %d", fountain, first, f.part, next)
				}
				read := receive.FrameParts(f.sealed)
				if len(read) != len(f.parts) {
					t.Fatalf("fountain=%t, from %d: %d of %d frames open", fountain, first, len(read), len(f.parts))
				}
				for i, n := range f.parts {
					if uint64(read[i].First) != next || read[i].Count != n {
						t.Fatalf("fountain=%t, from %d: a frame has the parts %+v, want %d from %d", fountain, first, read[i], n, next)
					}
					next = (next + uint64(n)) % loop
					sent += uint64(n)
				}
				if _, err := c.AddBytes(f.sealed); err != nil {
					t.Fatal(err)
				}
			}
			if sent != loop {
				t.Errorf("fountain=%t, from %d: %d parts sent of %d", fountain, first, sent, loop)
			}
			if _, got, err := c.FileByID(st.FileID()); err != nil || !bytes.Equal(got, data) {
				t.Errorf("fountain=%t, from %d: %d bytes, %v", fountain, first, len(got), err)
			}
		}
	}
}

func TestFrameSizesRespectCapacity(t *testing.T) {
	capacity := Capacity(smallPlan)
	st, err := Encode(`f.bin`, bytes.Repeat([]byte{0x33}, 4096), &Options{Plan: smallPlan})
	if err != nil {
		t.Fatal(err)
	}
	// qS header, one part, and the seal
	const minSealedLen = 14 + barcodestream.PartLen + receive.SealLen
	for sealed := range st.FrameBytes() {
		if len(sealed) < minSealedLen || len(sealed) > capacity+receive.SealLen {
			t.Fatalf("sealed frame length %d outside [%d,%d]", len(sealed), minSealedLen, capacity+receive.SealLen)
		}
	}
}

func TestRenderedGeometryIsStable(t *testing.T) {
	data := make([]byte, 1200)
	rand.NewChaCha8([32]byte{2}).Read(data)
	plan := smallPlan
	plan.QuietZone = true
	st, err := Encode(`f.bin`, data,
		&Options{Plan: plan, ModulePx: 2, MarginModules: 3})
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

func TestQuietZone(t *testing.T) {
	data := make([]byte, 1200)
	rand.NewChaCha8([32]byte{3}).Read(data)
	bare, err := Encode(`f.bin`, data, &Options{Plan: smallPlan, ModulePx: 2})
	if err != nil {
		t.Fatal(err)
	}
	// version 8 is a square of 49 modules, which JAB Code needs nothing around
	if got := bare.ImageDimensions(); got != image.Pt(2*49, 2*49) {
		t.Fatalf("a code of %v by default, want no quiet zone", got)
	}
	plan := smallPlan
	plan.QuietZone = true
	framed, err := bare.WithPlan(plan)
	if err != nil {
		t.Fatal(err)
	}
	// the symbol alone, with the same content
	const margin = 2 * 2
	want := framed.ImageDimensions().Sub(image.Pt(2*margin, 2*margin))
	if got := bare.ImageDimensions(); got != want {
		t.Fatalf("ImageDimensions = %v, want %v", got, want)
	}
	for _, sealed := range bare.FrameBytesFrom(0) {
		got, err := bare.Render(sealed)
		if err != nil {
			t.Fatal(err)
		}
		whole, err := framed.Render(sealed)
		if err != nil {
			t.Fatal(err)
		}
		if size := got.Bounds().Size(); size != want {
			t.Fatalf("frame size = %v, want %v", size, want)
		}
		for y := range want.Y {
			for x := range want.X {
				r, g, b, _ := got.At(x, y).RGBA()
				if wr, wg, wb, _ := whole.At(x+margin, y+margin).RGBA(); r != wr || g != wg || b != wb {
					t.Fatalf("pixel %d,%d differs from the code with a quiet zone", x, y)
				}
			}
		}
		return
	}
}

func TestRenderingHonorsCancellation(t *testing.T) {
	st, err := Encode(`f.bin`, bytes.Repeat([]byte{0x77}, 4096), &Options{Plan: smallPlan})
	if err != nil {
		t.Fatal(err)
	}
	yields := 0
	st.Frames()(func(img *image.Paletted, err error) bool {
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

func TestOptionsAreResolved(t *testing.T) {
	st, err := Encode(`f.bin`, []byte(`payload`), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := Options{Plan: Plan{Colors: 8, Version: 20, ECC: 1}, ModulePx: 8, MarginModules: 2, FPS: 5, Redundancy: 2}
	if got := st.Options(); !reflect.DeepEqual(got, want) {
		t.Errorf("default options = %+v, want %+v", got, want)
	}

	chosen := Options{Plan: Plan{Colors: 4, Version: 8, ECC: 6}, ModulePx: 3, MarginModules: 1, FPS: 4, Redundancy: 3, Fountain: true}
	st, err = Encode(`f.bin`, []byte(`payload`), &chosen)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Options(); !reflect.DeepEqual(got, chosen) {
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
