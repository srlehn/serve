package main

import (
	"bytes"
	"math/rand/v2"
	"testing"

	qrstream "github.com/srlehn/serve/qrstream"
)

func TestBuildGIF(t *testing.T) {
	st, err := qrstream.Encode("g.txt", bytes.Repeat([]byte("loop "), 400), &qrstream.Options{Version: 10, Level: qrstream.Q})
	if err != nil {
		t.Fatal(err)
	}
	g, err := buildGIF(st, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Image) != st.NumFrames() || g.LoopCount != 0 {
		t.Errorf("GIF: %d frames (want %d), loop %d (want 0)", len(g.Image), st.NumFrames(), g.LoopCount)
	}
	if g.Delay[0] != 20 {
		t.Errorf("delay = %d, want 20 (5 fps)", g.Delay[0])
	}
}

// The collector waits for a few more parts after a failed try, which a
// recording that ends there never brings although it holds enough.
func TestFinishUsesEveryPartOfARecording(t *testing.T) {
	// 1024 parts, the first 1024 coded parts of which are not
	// independent, while the first 1025 rebuild the file; the file's name
	// would take the place of one
	data := make([]byte, 8185)
	rand.NewChaCha8([32]byte{3}).Read(data)
	st, err := qrstream.Encode("f", data, &qrstream.Options{Version: 5, Level: qrstream.Q, Fountain: true, NoEarlyName: true})
	if err != nil {
		t.Fatal(err)
	}
	c := qrstream.NewCollector()
	var last qrstream.Progress
	parts := 0
	for raw := range st.FrameBytes() {
		if last, err = c.AddBytes(raw); err != nil {
			t.Fatal(err)
		}
		if last.Total != 1024 {
			t.Fatalf("the file has %d parts, want 1024", last.Total)
		}
		if parts += 5; parts < 1025 {
			if _, _, err := finish(c, last); parts == 1000 && err == nil {
				t.Fatal("1000 parts finished a file of 1024")
			}
			continue
		}
		break
	}
	if last.Done {
		t.Fatal("the collector finished by itself, so this tests nothing")
	}
	if name, got, err := finish(c, last); err != nil || name != "f" || !bytes.Equal(got, data) {
		t.Errorf("after %d parts: %q, %d bytes, %v", parts, name, len(got), err)
	}
}
