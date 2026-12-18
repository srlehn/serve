//go:build !(js && wasm)

package jabstream

import (
	"bytes"
	"image/png"
	"io"
	"math/rand/v2"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Frames rendered in parallel must still go out in loop order, and the
// loop must repeat, or a receiver sees seeds out of sequence.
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
	if len(want) < 2 {
		t.Fatalf("want at least 2 frames, got %d", len(want))
	}

	srv := httptest.NewServer(st)
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	// closed before srv.Close, which waits for the handler to return
	defer resp.Body.Close()
	_, params, err := mime.ParseMediaType(resp.Header.Get(`Content-Type`))
	if err != nil {
		t.Fatal(err)
	}
	parts := multipart.NewReader(resp.Body, params[`boundary`])
	for i := range 2*len(want) + 1 {
		part, err := parts.NextPart()
		if err != nil {
			t.Fatalf("part %d: %v", i, err)
		}
		got, err := io.ReadAll(part)
		if err != nil {
			t.Fatalf("part %d: %v", i, err)
		}
		if !bytes.Equal(got, want[i%len(want)]) {
			t.Fatalf("part %d is not frame %d of the loop", i, i%len(want))
		}
	}
}
