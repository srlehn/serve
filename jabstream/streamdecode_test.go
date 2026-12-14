package jabstream

import (
	"bytes"
	"math/rand/v2"
	"testing"

	"github.com/srlehn/jabcode"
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
	} {
		t.Run(tt.name, func(t *testing.T) { decodeLoop(t, tt.opt) })
	}
}
