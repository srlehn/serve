package main

import (
	"bytes"
	"log"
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
