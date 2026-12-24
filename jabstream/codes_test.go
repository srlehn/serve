package jabstream

import (
	"bytes"
	"context"
	"math/rand/v2"
	"testing"
	"testing/synctest"
)

func TestCodes(t *testing.T) {
	data := make([]byte, 1200)
	rand.NewChaCha8([32]byte{2}).Read(data)
	encode := func(plan Plan, data []byte, still bool) *Stream {
		st, err := Encode(`f.bin`, data, &Options{Plan: plan, Still: still})
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	st := encode(smallPlan, data, false)
	var loop []codeFrame
	for frame := range st.frames(0) {
		loop = append(loop, frame)
	}
	if len(loop) < 3 {
		t.Fatalf("%d codes in the loop, want at least 3", len(loop))
	}
	// Its codes are too small for most of the frames.
	broken := *st
	broken.plan = encode(Plan{Colors: 8, Version: 6}, data, false).plan

	// A bubble fails if a goroutine outlasts it.
	synctest.Test(t, func(t *testing.T) {
		for _, parallel := range []int{0, 1, 4} {
			at := 1
			for code, err := range st.Codes(t.Context(), loop[at].part, parallel) {
				want := loop[at%len(loop)]
				if err != nil || code.Part != want.part || len(code.Parts) != len(want.parts) {
					t.Fatalf("code %d of the loop is %d with %v, %v", at, code.Part, code.Parts, err)
				}
				if modules, err := st.Modules(want.sealed); err != nil || !bytes.Equal(code.Modules.Pix, modules.Pix) {
					t.Fatalf("code %d of the loop has other modules, %v", at, err)
				}
				if at++; at > 2*len(loop) {
					break
				}
			}
			if at <= 2*len(loop) {
				t.Errorf("the sequence ended after code %d", at)
			}
		}

		failed, at := 0, 0
		for code, err := range broken.Codes(t.Context(), 0, 2) {
			if want := loop[at%len(loop)].part; code.Part != want {
				t.Fatalf("with errors, code %d is %d, want %d", at, code.Part, want)
			}
			if err != nil {
				failed++
			}
			if at++; at == 2*len(loop) {
				break
			}
		}
		if failed < 2 || at != 2*len(loop) {
			t.Errorf("%d of %d codes failed, want the sequence to go on after them", failed, at)
		}

		count := 0
		for _, err := range encode(Plan{Version: 20}, []byte(`payload`), true).Codes(t.Context(), 5, 4) {
			if count++; err != nil {
				t.Error(err)
			}
		}
		if count != 1 {
			t.Errorf("a still stream has %d codes", count)
		}

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		count = 0
		for range st.Codes(ctx, 0, 4) {
			count++
			cancel()
		}
		if count != 1 {
			t.Errorf("%d codes came although the context ended at the first", count)
		}
	})
}
