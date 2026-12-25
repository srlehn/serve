package jabstream

import (
	"bytes"
	"errors"
	"image"
	"image/draw"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/srlehn/jabcode"
	"github.com/srlehn/serve/internal/barcodestream"
	"github.com/srlehn/serve/jabstream/receive"
)

// decodeLoop drives the full receiver pipeline the browser worker
// runs: rendered frames through one jabcode Stream decoder, sealed
// bytes through the envelope check into receive.Collector. Options
// with a small version keep each frame cheap; incompressible data
// forces several frames.
func decodeLoop(t *testing.T, options Options) {
	t.Helper()
	data := make([]byte, 600)
	if options.Plan.Area != (image.Point{}) {
		data = make([]byte, 5000)
	}
	rand.NewChaCha8([32]byte{1}).Read(data)
	st, err := Encode(`stream.bin`, data, &options)
	if err != nil {
		t.Fatal(err)
	}
	if st.NumFrames() < 2 {
		t.Fatalf("want a multi-frame stream, got %d", st.NumFrames())
	}
	decoder := jabcode.NewStream()
	c := receive.NewCollector(receive.Limits{})
	frames := 0
	for img, err := range st.Frames() {
		if err != nil {
			t.Fatalf("render frame %d: %v", frames, err)
		}
		msg, err := decoder.DecodeMessage(img)
		if err != nil {
			t.Fatalf("decode frame %d: %v", frames, err)
		}
		if _, err := c.AddBytes(msg.Data); err != nil {
			t.Fatalf("collect frame %d: %v", frames, err)
		}
		frames++
	}
	name, got, err := c.FileByID(st.FileID())
	if err != nil {
		t.Fatalf("after %d frames: %v", frames, err)
	}
	if name != `stream.bin` || !bytes.Equal(got, data) {
		t.Fatal("round-trip mismatch")
	}
}

// A receiver that never sees one corner of a docked code finishes the
// file from the other symbols, also if it has no primary but those of
// the first codes.
func TestCoveredSymbolCostsOnlyItsParts(t *testing.T) {
	data := make([]byte, 4000)
	rand.NewChaCha8([32]byte{2}).Read(data)
	st, err := Encode(`f.bin`, data, &Options{Plan: Plan{Area: image.Pt(86, 66)}, ModulePx: 6, Fountain: true, Redundancy: 4})
	if err != nil {
		t.Fatal(err)
	}
	decoder := jabcode.NewStream()
	c := receive.NewCollector(receive.Limits{})
	var sequence receive.Sequence
	frames := 0
	for img, err := range st.Frames() {
		if err != nil {
			t.Fatal(err)
		}
		frames++
		covered := image.NewRGBA(img.Rect)
		draw.Draw(covered, covered.Rect, img, image.Point{}, draw.Src)
		corner := image.Rect(0, 0, side(1)*6, side(1)*6)
		draw.Draw(covered, corner.Add(covered.Rect.Max.Sub(corner.Max)), image.White, image.Point{}, draw.Src)
		_, err := decoder.DecodeMessage(covered)
		var partial *jabcode.PartialError
		if !errors.As(err, &partial) {
			t.Fatalf("frame %d with a covered corner: %v, want a partial read", frames, err)
		}
		if len(partial.Parts) != 8 {
			t.Errorf("frame %d: %d symbols read, want 8", frames, len(partial.Parts))
		}
		var content []byte
		for _, part := range partial.Parts {
			data, ok := part.Bytes()
			if !ok {
				t.Errorf("frame %d, position %d: no whole bytes", frames, part.Position)
			}
			if part.Position > 0 || frames <= 2 {
				content = append(content, data...)
			}
		}
		if _, err := c.AddBytes(sequence.Complete(content)); err != nil {
			t.Errorf("frame %d: %v", frames, err)
		}
		if c.Done() {
			break
		}
	}
	if _, got, err := c.FileByID(st.FileID()); err != nil || !bytes.Equal(got, data) {
		t.Errorf("after %d frames: %d bytes, %v", frames, len(got), err)
	}
}

// A file that one symbol completes is one code in the smallest symbol
// that holds it, in about the plan's proportions, and decodes alone; a
// larger file stays a stream with the plan that was asked for.
func TestStill(t *testing.T) {
	for _, tt := range []struct {
		name  string
		size  int
		plan  Plan
		still bool
	}{
		{`tiny, in an area`, 10, Plan{Area: image.Pt(230, 120)}, true},
		{`tiny, in an upright area`, 10, Plan{Area: image.Pt(45, 100)}, true},
		{`tiny, in a version`, 10, Plan{Version: 20}, true},
		{`small, in docked symbols`, 500, Plan{Area: image.Pt(86, 66)}, true},
		{`more than a version holds`, 600, Plan{Version: 8}, false},
		{`more than one symbol holds`, 1200, Plan{Area: image.Pt(86, 66)}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			data := make([]byte, tt.size)
			rand.NewChaCha8([32]byte{5}).Read(data)
			st, err := Encode(`f.bin`, data, &Options{Plan: tt.plan, ModulePx: 6, Fountain: true, Redundancy: math.MaxFloat64, Still: true})
			if err != nil {
				t.Fatal(err)
			}
			if st.Still() != tt.still {
				t.Fatalf("still = %t", st.Still())
			}
			plan := st.Options().Plan
			if !tt.still {
				if plan.Area != tt.plan.Area || plan.Version != tt.plan.Version || plan.Single || st.NumFrames() < 2 {
					t.Errorf("plan = %+v with %d frames", plan, st.NumFrames())
				}
				return
			}
			smaller := plan
			smaller.Area = plan.Area.Sub(image.Pt(4, 4))
			need, _ := st.core.FirstParts(st.PartsPerFrame())
			if n, _ := barcodestream.PartsPerFrame(Capacity(smaller)); n >= need {
				t.Errorf("area %v is not the smallest for %d parts", plan.Area, need)
			}
			// from any part on, the code is the same
			frames := 0
			var sealed []byte
			for part, frame := range st.FrameBytesFrom(1234) {
				if part != 0 {
					t.Errorf("the code starts at part %d", part)
				}
				sealed = frame
				frames++
			}
			if frames != 1 || st.NumFrames() != 1 {
				t.Fatalf("%d frames, NumFrames %d, want 1", frames, st.NumFrames())
			}
			img, err := st.Render(sealed)
			if err != nil {
				t.Fatal(err)
			}
			msg, err := jabcode.NewStream().DecodeMessage(img)
			if err != nil {
				t.Fatalf("decode at area %v: %v", plan.Area, err)
			}
			c := receive.NewCollector(receive.Limits{})
			if _, err := c.AddBytes(msg.Data); err != nil {
				t.Fatal(err)
			}
			if _, got, err := c.FileByID(st.FileID()); err != nil || !bytes.Equal(got, data) {
				t.Errorf("file from one code: %d bytes, %v", len(got), err)
			}

			// another plan may be too small for it
			next, err := st.WithPlan(Plan{Version: 6})
			if err != nil {
				t.Fatal(err)
			}
			if next.FileID() != st.FileID() || next.Still() != (tt.size == 10) {
				t.Errorf("after a change of plan still = %t", next.Still())
			}
		})
	}
}

func TestJabcodeStreamDecode(t *testing.T) {
	for _, tt := range []struct {
		name string
		opt  Options
	}{
		{`default ECC`, Options{Plan: Plan{Version: 4}, ModulePx: 4}},
		{`lowest ECC`, Options{Plan: Plan{Version: 4, ECC: 1}, ModulePx: 4}},
		{`highest ECC`, Options{Plan: Plan{Version: 8, ECC: 10}, ModulePx: 4}},
		{`4 colors`, Options{Plan: Plan{Colors: 4, Version: 6}, ModulePx: 4}},
		{`other module size and rate`, Options{Plan: Plan{Version: 4}, ModulePx: 7, FPS: 5}},
		{`fountain`, Options{Plan: Plan{Version: 4, ECC: 6}, ModulePx: 4, Fountain: true}},
		{`filled area`, Options{Plan: Plan{Area: image.Pt(86, 66)}, ModulePx: 6}},
		{`quiet zone`, Options{Plan: Plan{Version: 4, QuietZone: true}, ModulePx: 4}},
		{`filled area, quiet zone`, Options{Plan: Plan{Area: image.Pt(86, 66), QuietZone: true}, ModulePx: 6}},
		{`area of one symbol`, Options{Plan: Plan{Area: image.Pt(86, 42), Single: true}, ModulePx: 6}},
		{`filled upright area, own ECC`, Options{Plan: Plan{Area: image.Pt(66, 86), ECC: 5}, ModulePx: 6}},
	} {
		t.Run(tt.name, func(t *testing.T) { decodeLoop(t, tt.opt) })
	}
}
