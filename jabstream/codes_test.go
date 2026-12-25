package jabstream

import (
	"bytes"
	"context"
	"errors"
	"image"
	"math/rand/v2"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/srlehn/jabcode/jabenc"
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

// testEncoder encodes with the plan itself and counts what it is asked for.
type testEncoder struct {
	plan              *jabenc.OpaquePlan
	fallback, failure error
	payloads          [][]byte
	closed            int
}

func (e *testEncoder) Encode(payloads ...[]byte) ([]image.Image, error) {
	for _, payload := range payloads {
		e.payloads = append(e.payloads, bytes.Clone(payload))
	}
	var pictures []image.Image
	for _, payload := range payloads {
		picture, err := e.plan.Encode(payload)
		if err != nil {
			return nil, err
		}
		pictures = append(pictures, picture)
	}
	return pictures, e.failure
}

func (e *testEncoder) Fallback() error { return e.fallback }

func (e *testEncoder) Close() error { e.closed++; return nil }

// The codes are the same whatever encodes them. They do not wait for an encoder
// to open, and one that is of no use leaves them to the processor.
func TestCodesOfAnEncoder(t *testing.T) {
	data := make([]byte, 1200)
	rand.NewChaCha8([32]byte{3}).Read(data)
	failure := errors.New(`failure`)
	for _, test := range []struct {
		name         string
		opening      error
		encoder      testEncoder
		used, closed int
		failed       bool
	}{
		{name: `encoder`, used: 1, closed: 1},
		{name: `encoder that fails`, encoder: testEncoder{failure: failure}, used: 1, closed: 1, failed: true},
		{name: `encoder that falls back`, encoder: testEncoder{fallback: failure}, closed: 1},
		{name: `no encoder`, opening: failure},
	} {
		t.Run(test.name, func(t *testing.T) {
			// A bubble fails if a goroutine outlasts it.
			synctest.Test(t, func(t *testing.T) {
				open := make(chan struct{})
				st, err := Encode(`f.bin`, data, &Options{Plan: smallPlan, NewEncoder: func(plan *jabenc.OpaquePlan) (Encoder, error) {
					<-open
					test.encoder.plan = plan
					return &test.encoder, test.opening
				}})
				if err != nil {
					t.Fatal(err)
				}
				var loop []codeFrame
				for frame := range st.frames(0) {
					loop = append(loop, frame)
				}
				// before is more than what is ready ahead
				const before, codes = 4 * encoderBatch, 8 * encoderBatch
				at := 0
				for code, err := range st.Codes(t.Context(), 0, 2) {
					want := loop[at%len(loop)]
					if code.Part != want.part || err != nil && at < before || at == codes-1 && (err != nil) != test.failed {
						t.Fatalf("code %d is %d with %v", at, code.Part, err)
					}
					if err == nil {
						if modules, err := st.Modules(want.sealed); err != nil || !bytes.Equal(code.Modules.Pix, modules.Pix) {
							t.Fatalf("code %d has other modules, %v", at, err)
						}
					}
					if at++; at == before {
						close(open)
						synctest.Wait()
					}
					if at == codes {
						break
					}
				}
				synctest.Wait()
				if got := min(len(test.encoder.payloads), 1); got != test.used || test.encoder.closed != test.closed {
					t.Errorf("the encoder got %d codes and was closed %d times", len(test.encoder.payloads), test.encoder.closed)
				}
			})
		})
	}

	// From its first code on the encoder gets every one. If the processor still
	// took some of them, a batch could wait for a code that comes only after one
	// of the batch is shown.
	for range 50 {
		synctest.Test(t, func(t *testing.T) {
			open := make(chan struct{})
			encoder := &testEncoder{}
			st, err := Encode(`f.bin`, data, &Options{Plan: smallPlan, NewEncoder: func(plan *jabenc.OpaquePlan) (Encoder, error) {
				<-open
				encoder.plan = plan
				return encoder, nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			at := 0
			for _, err := range st.Codes(t.Context(), 0, 4*encoderBatch) {
				if err != nil {
					t.Fatal(err)
				}
				if at++; at == encoderBatch {
					close(open)
				}
				if at == 16*encoderBatch {
					break
				}
			}
			synctest.Wait()
			var loop [][]byte
			for sealed := range st.FrameBytes() {
				loop = append(loop, bytes.Clone(sealed))
			}
			if len(encoder.payloads) == 0 {
				t.Fatal(`the encoder got no code`)
			}
			first := slices.IndexFunc(loop, func(sealed []byte) bool { return bytes.Equal(sealed, encoder.payloads[0]) })
			for i, payload := range encoder.payloads {
				if !bytes.Equal(payload, loop[(first+i)%len(loop)]) {
					t.Fatalf("the encoder did not get code %d after its first", i)
				}
			}
		})
	}

	st, err := Encode(`f.bin`, []byte(`payload`), &Options{Still: true, NewEncoder: func(*jabenc.OpaquePlan) (Encoder, error) {
		t.Error(`a still code opens an encoder`)
		return nil, failure
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range st.Codes(t.Context(), 0, 1) {
		if err != nil {
			t.Error(err)
		}
	}
}
