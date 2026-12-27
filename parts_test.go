package main

import (
	"bytes"
	"log"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"

	"github.com/srlehn/serve/internal/webui"
	"github.com/srlehn/serve/jabstream"
)

// jabPartsPerFrame returns the parts a /jab/ symbol of plan carries.
func jabPartsPerFrame(t *testing.T, plan jabstream.Plan) int {
	t.Helper()
	st, err := jabstream.Encode(`f.bin`, []byte(`payload`), &jabstream.Options{Plan: plan, Fountain: true, Redundancy: webui.EveryCode})
	if err != nil {
		t.Fatal(err)
	}
	return st.PartsPerFrame()
}

// A page that sends a file with other settings goes on with the file that serve
// has coded, and one that sends it anew gets the file as it is by then. Another
// file never comes under the number of this one.
func TestSettingsKeepTheCodedFile(t *testing.T) {
	var logged bytes.Buffer
	srv, dir := testServerWithOptions(t, log.New(&logged, ``, 0), 0)
	write := func(name string, seed byte) {
		data := make([]byte, 8<<10)
		rand.NewChaCha8([32]byte{seed}).Read(data)
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`f.bin`, 1)
	write(`g.bin`, 2)
	fileID := regexp.MustCompile(`(?m)^jab stream start .* file_id=([0-9a-f]{8}) .* colors=(\d) `)
	sent := func(target, colors string) string {
		t.Helper()
		logged.Reset()
		barcodeStreamFrames(t, srv.jab, target, 1)
		m := fileID.FindStringSubmatch(logged.String())
		if m == nil || m[2] != colors {
			t.Fatalf("%s logged %q, want %s colors", target, logged.String(), colors)
		}
		return m[1]
	}
	first := sent(`/jab/f.bin?send=0.1`, `8`)
	write(`f.bin`, 3)
	if got := sent(`/jab/f.bin?send=0.1&colors=4&name=0`, `4`); got != first {
		t.Errorf("other settings send %s, want %s", got, first)
	}
	other := sent(`/jab/g.bin?send=0.1`, `8`)
	if other == first {
		t.Error("another file was not sent")
	}
	for _, target := range []string{`/jab/f.bin?send=0.2`, `/jab/f.bin`} {
		if got := sent(target, `8`); got == first || got == other {
			t.Errorf("%s sends %s, a file from before", target, got)
		}
	}
	// neither other senders nor the end of the file itself take it from an open one
	if err := os.Remove(filepath.Join(dir, `f.bin`)); err != nil {
		t.Fatal(err)
	}
	if got := sent(`/jab/f.bin?send=0.1`, `8`); got != first {
		t.Errorf("a sender gets %s after others were opened, want %s", got, first)
	}
	write(`f.bin`, 3)
	for i := range 4 {
		sent(`/jab/g.bin?send=1.`+strconv.Itoa(i), `8`)
	}
	if got := sent(`/jab/f.bin?send=0.1`, `8`); got == first {
		t.Error("serve keeps the files of more senders than it should")
	}
	// a file that was not there is looked for again
	rec := httptest.NewRecorder()
	srv.jab(rec, httptest.NewRequest(http.MethodGet, `/jab/new.bin?send=0.3`, nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("a missing file returned %d", rec.Code)
	}
	write(`new.bin`, 4)
	sent(`/jab/new.bin?send=0.3`, `8`)

	// QR has no log of its streams, but its codes tell
	qr := func(target string) []byte {
		codes, _ := barcodeStreamFrames(t, srv.qr, target, 1)
		return codes[0]
	}
	before := qr(`/qr/f.bin?send=0.1`)
	write(`f.bin`, 5)
	if low := qr(`/qr/f.bin?send=0.1&ecc=L`); bytes.Equal(low, before) {
		t.Error("the error correction of the QR codes did not change")
	}
	if !bytes.Equal(qr(`/qr/f.bin?send=0.1`), before) {
		t.Error("other settings send another file by QR")
	}
	if bytes.Equal(qr(`/qr/f.bin?send=0.2`), before) {
		t.Error("a new QR sender sends the file from before")
	}
}

// A restarted stream goes on with the parts after the last one sent,
// so its receiver gets new parts instead of the first ones again,
// whatever symbol plan the new request asks for.
func TestJABStreamsGoOnWithTheirParts(t *testing.T) {
	base, ecc10 := jabPartsPerFrame(t, jabstream.Plan{}), jabPartsPerFrame(t, jabstream.Plan{ECC: 10})
	first := regexp.MustCompile(`(?m)^jab stream start t=\d+ stream=\d+ first=(\d+) `)
	var logged bytes.Buffer
	srv, dir := testServerWithOptions(t, log.New(&logged, ``, 0), 0)
	if err := os.WriteFile(filepath.Join(dir, `f.bin`), streamData(), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		query  string
		frames int
		first  int
	}{
		{`?fps=60`, 3, 0},
		{`?fps=60`, 2, 3 * base},
		{`?fps=60&ecc=10`, 1, 5 * base},
		{`?fps=60&module=3`, 1, 5*base + ecc10},
	} {
		logged.Reset()
		barcodeStreamFrames(t, srv.jab, `/jab/f.bin`+tt.query, tt.frames)
		m := first.FindStringSubmatch(logged.String())
		if m == nil {
			t.Fatalf("%s logged %q, want a start line", tt.query, logged.String())
		}
		if got, _ := strconv.Atoi(m[1]); got != tt.first {
			t.Errorf("%s started at part %d, want %d", tt.query, got, tt.first)
		}
	}
}
