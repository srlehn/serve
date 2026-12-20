//go:build !(js && wasm)

package jabstream

import (
	"bytes"
	"image/png"
	"io"
	"math"
	"math/rand/v2"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Frames rendered in parallel must still go out in loop order, and the
// loop must repeat, or a receiver sees parts out of sequence.
func TestServeHTTPSendsFramesInLoopOrder(t *testing.T) {
	data := make([]byte, 1200)
	rand.NewChaCha8([32]byte{2}).Read(data)
	st, err := Encode(`f.bin`, data, &Options{Plan: smallPlan, ModulePx: 2, FPS: 1000})
	if err != nil {
		t.Fatal(err)
	}
	var want [][]byte
	for img, err := range st.Frames() {
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		want = append(want, buf.Bytes())
	}
	n := len(want)
	if n < 2 {
		t.Fatalf("want at least 2 frames, got %d", n)
	}
	var starts []uint64
	for part := range st.FrameBytesFrom(0) {
		starts = append(starts, part)
	}

	for _, frame := range []int{0, n - 1} {
		first := starts[frame]
		var mu sync.Mutex
		var sent []uint64
		sender := &Sender{Stream: st, First: first, Sent: func(part uint64, _ []int, _ time.Time) {
			mu.Lock()
			sent = append(sent, part)
			mu.Unlock()
		}}
		srv := httptest.NewServer(sender)
		resp, err := http.Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		_, params, err := mime.ParseMediaType(resp.Header.Get(`Content-Type`))
		if err != nil {
			t.Fatal(err)
		}
		parts := multipart.NewReader(resp.Body, params[`boundary`])
		for i := range 2*n + 1 {
			part, err := parts.NextPart()
			if err != nil {
				t.Fatalf("first %d, part %d: %v", first, i, err)
			}
			got, err := io.ReadAll(part)
			if err != nil {
				t.Fatalf("first %d, part %d: %v", first, i, err)
			}
			if !bytes.Equal(got, want[(frame+i)%n]) {
				t.Fatalf("first %d: part %d is not frame %d of the loop", first, i, (frame+i)%n)
			}
		}
		// closed before srv.Close, which waits for the handler to return
		resp.Body.Close()
		srv.Close()
		if len(sent) < 2*n+1 {
			t.Fatalf("first %d: Sent reported %d frames, want at least %d", first, len(sent), 2*n+1)
		}
		for i, part := range sent {
			if want := starts[(frame+i)%n]; part != want {
				t.Fatalf("first %d: Sent reported part %d for frame %d, want %d", first, part, i, want)
			}
		}
	}
}

// A rate set while the stream runs takes effect for the next frame.
func TestSenderSetFPS(t *testing.T) {
	st, err := Encode(`f.bin`, []byte(`payload`), &Options{Plan: smallPlan, ModulePx: 2, FPS: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	sender := &Sender{Stream: st, MaxFPS: 1000}
	for _, bad := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		if sender.SetFPS(bad) == nil {
			t.Errorf("SetFPS(%g) accepted", bad)
		}
	}
	if got := sender.FPS(); got != 0.5 {
		t.Fatalf("FPS before SetFPS = %g, want the stream's 0.5", got)
	}
	var count atomic.Int32
	sender.Sent = func(uint64, []int, time.Time) {
		// at 0.5 fps the second frame would wait two seconds
		if count.Add(1) == 1 {
			if err := sender.SetFPS(1000); err != nil {
				t.Error(err)
			}
		}
	}
	srv := httptest.NewServer(sender)
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, params, err := mime.ParseMediaType(resp.Header.Get(`Content-Type`))
	if err != nil {
		t.Fatal(err)
	}
	parts := multipart.NewReader(resp.Body, params[`boundary`])
	start := time.Now()
	for i := range 5 {
		if _, err := parts.NextPart(); err != nil {
			t.Fatalf("part %d: %v", i, err)
		}
	}
	if elapsed := time.Since(start); elapsed >= 2*time.Second {
		t.Fatalf("5 frames took %v; the rate set after the first did not apply", elapsed)
	}
}
