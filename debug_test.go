//go:build serve_debug

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/pflag"
)

// testServerWithDebug returns a server with the debug features that args
// turn on.
func testServerWithDebug(t *testing.T, logger *log.Logger, args ...string) (*server, string) {
	t.Helper()
	srv, dir := testServerWithOptions(t, logger, 0)
	flags := pflag.NewFlagSet(``, pflag.ContinueOnError)
	apply := debugFlags(flags)
	if err := flags.Parse(args); err != nil {
		t.Fatal(err)
	}
	if err := apply(srv); err != nil {
		t.Fatal(err)
	}
	return srv, dir
}

func TestStoreFrameRoundTrip(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), `field-`)
	srv, _ := testServerWithDebug(t, log.New(io.Discard, ``, 0), `--store-frames`, prefix)
	handler := srv.mux()

	// arbitrary alpha proves the store is lossless beyond the
	// opaque frames a real camera produces
	img := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	for i := range img.Pix {
		img.Pix[i] = uint8(i * 7)
	}
	target := frameStorePath + `?w=3&h=2&vw=6&vh=4&zoom=2.00&crop=1.33&backend=jab&t=1721&seq=5&dropped=2&file_id=46b77308`
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, target, bytes.NewReader(img.Pix)))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("store status = %d, body %q", rec.Code, rec.Body.String())
	}

	pngs, err := filepath.Glob(prefix + `*.png`)
	if err != nil || len(pngs) != 1 {
		t.Fatalf("stored PNGs = %v, %v; want exactly one", pngs, err)
	}
	f, err := os.Open(pngs[0])
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	decoded, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if !decoded.Bounds().Eq(img.Bounds()) {
		t.Fatalf("stored frame bounds = %v, want %v", decoded.Bounds(), img.Bounds())
	}
	for y := 0; y < 2; y++ {
		for x := 0; x < 3; x++ {
			got := color.NRGBAModel.Convert(decoded.At(x, y)).(color.NRGBA)
			if want := img.NRGBAAt(x, y); got != want {
				t.Fatalf("stored pixel (%d,%d) = %v, want %v", x, y, got, want)
			}
		}
	}

	metaBytes, err := os.ReadFile(prefix + `frames.jsonl`)
	if err != nil {
		t.Fatal(err)
	}
	var meta frameMeta
	if err := json.Unmarshal(bytes.TrimSpace(metaBytes), &meta); err != nil {
		t.Fatalf("metadata line %q: %v", metaBytes, err)
	}
	if meta.File != filepath.Base(pngs[0]) || meta.Width != 3 || meta.Height != 2 ||
		meta.VideoWidth != 6 || meta.VideoHeight != 4 || meta.Backend != `jab` || meta.PageTimeMS != 1721 {
		t.Fatalf("metadata = %+v", meta)
	}
	if meta.Zoom != 2 || meta.CropZoom != 1.33 {
		t.Fatalf("metadata zoom = %v crop = %v, want 2 and 1.33", meta.Zoom, meta.CropZoom)
	}
	if meta.Seq != 5 || meta.Dropped != 2 {
		t.Fatalf("metadata seq = %d dropped = %d, want 5 and 2", meta.Seq, meta.Dropped)
	}
	if meta.FileID != `46b77308` {
		t.Fatalf("metadata file_id = %q, want 46b77308", meta.FileID)
	}
}

func TestStoreFrameWithoutFileID(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), `field-`)
	srv, _ := testServerWithDebug(t, log.New(io.Discard, ``, 0), `--store-frames`, prefix)
	rec := httptest.NewRecorder()
	srv.mux().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, frameStorePath+`?w=1&h=1`, bytes.NewReader(make([]byte, 4))))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("store status = %d, body %q", rec.Code, rec.Body.String())
	}
	metaBytes, err := os.ReadFile(prefix + `frames.jsonl`)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(metaBytes, []byte(`file_id`)) {
		t.Fatalf("metadata without a file_id parameter carries one: %s", metaBytes)
	}
}

func TestStoreFrameRejectsBadFrames(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), `field-`)
	srv, _ := testServerWithDebug(t, log.New(io.Discard, ``, 0), `--store-frames`, prefix)
	handler := srv.mux()

	for name, tc := range map[string]struct {
		method string
		target string
		body   []byte
		status int
	}{
		`get`:             {http.MethodGet, frameStorePath + `?w=1&h=1`, nil, http.StatusMethodNotAllowed},
		`zero width`:      {http.MethodPost, frameStorePath + `?w=0&h=2`, make([]byte, 8), http.StatusBadRequest},
		`byte mismatch`:   {http.MethodPost, frameStorePath + `?w=2&h=2`, make([]byte, 8), http.StatusBadRequest},
		`huge dimensions`: {http.MethodPost, frameStorePath + `?w=100000&h=100000`, make([]byte, 8), http.StatusBadRequest},
		`file_id upper`:   {http.MethodPost, frameStorePath + `?w=1&h=1&file_id=46B77308`, make([]byte, 4), http.StatusBadRequest},
		`file_id short`:   {http.MethodPost, frameStorePath + `?w=1&h=1&file_id=46b7730`, make([]byte, 4), http.StatusBadRequest},
		`file_id long`:    {http.MethodPost, frameStorePath + `?w=1&h=1&file_id=46b773080`, make([]byte, 4), http.StatusBadRequest},
		`file_id non-hex`: {http.MethodPost, frameStorePath + `?w=1&h=1&file_id=46b7730g`, make([]byte, 4), http.StatusBadRequest},
		`file_id prefix`:  {http.MethodPost, frameStorePath + `?w=1&h=1&file_id=0x46b773`, make([]byte, 4), http.StatusBadRequest},
		`file_id escape`:  {http.MethodPost, frameStorePath + `?w=1&h=1&file_id=%22%0A%7Bx%7D`, make([]byte, 4), http.StatusBadRequest},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.target, bytes.NewReader(tc.body)))
		if rec.Code != tc.status {
			t.Errorf("%s: status = %d, want %d", name, rec.Code, tc.status)
		}
	}
	if pngs, _ := filepath.Glob(prefix + `*.png`); len(pngs) != 0 {
		t.Fatalf("rejected frames were stored: %v", pngs)
	}
}

// A session that stores nothing leaves no directory behind that looks as if
// it did.
func TestDataDirectoriesComeWithTheData(t *testing.T) {
	run := filepath.Join(t.TempDir(), `run`)
	frames, diag := filepath.Join(run, `frames`), filepath.Join(run, `diag`)
	srv, _ := testServerWithDebug(t, log.New(io.Discard, ``, 0), `--store-frames`, frames+`/`, `--decoder-diag`, diag+`/`)
	handler := srv.mux()
	if _, err := os.Stat(run); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("before any data the directory gives %v, want it not to exist", err)
	}
	for _, tt := range []struct {
		target, body, dir string
	}{
		{frameStorePath + `?w=1&h=1`, "\x00\x00\x00\x00", frames},
		{decoderDiagPath, `{"outcome":"no_finders"}`, diag},
	} {
		if _, err := os.Stat(tt.dir); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s before its data: %v, want it not to exist", tt.dir, err)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, tt.target, strings.NewReader(tt.body)))
		if rec.Code != http.StatusNoContent {
			t.Fatalf("%s: status %d, body %q", tt.target, rec.Code, rec.Body.String())
		}
		if entries, err := os.ReadDir(tt.dir); err != nil || len(entries) == 0 {
			t.Errorf("%s after its data: %d files, %v", tt.dir, len(entries), err)
		}
	}
}

func TestBrowserLoggingEnabledAndDefensive(t *testing.T) {
	var logs bytes.Buffer
	srv, _ := testServerWithDebug(t, log.New(&logs, ``, 0), `--browser-log`)
	handler := srv.mux()

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, `/f/`, nil))
	body := rec.Body.String()
	if !strings.Contains(body, `fetch('/log'`) || !strings.Contains(body, `searchParams.set('log', '1')`) {
		t.Fatalf("enabled page omits browser logging code: %q", body)
	}
	for target, want := range map[string]bool{`/qrworker.js?log=1`: true, `/jabworker.js?log=1`: true, `/qrworker.js`: false, `/jabworker.js`: false} {
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if got := strings.Contains(rec.Body.String(), `fetch('/log'`); rec.Code != http.StatusOK || got != want {
			t.Errorf("%s: status %d, logs %t, want %t", target, rec.Code, got, want)
		}
	}

	req := httptest.NewRequest(http.MethodPost, `http://serve.test/log`, strings.NewReader("scanner ready\nforged line"))
	req.Header.Set(`Origin`, `http://serve.test`)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("log status = %d, body %q", rec.Code, rec.Body.String())
	}
	if got := logs.String(); !strings.Contains(got, `browser message="scanner ready\nforged line"`) || strings.Contains(got, "\nforged line") {
		t.Fatalf("browser log was not safely quoted: %q", got)
	}

	req = httptest.NewRequest(http.MethodPost, `http://serve.test/log`, strings.NewReader(`cross origin`))
	req.Header.Set(`Origin`, `https://other.test`)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin log status = %d, want 403", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, `http://serve.test/log`, strings.NewReader(strings.Repeat(`x`, maxClientLog+1)))
	req.Header.Set(`Origin`, `http://serve.test`)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized log status = %d, want 413", rec.Code)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, `/log`, nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get(`Allow`) != http.MethodPost {
		t.Fatalf("wrong-method log response = %d Allow=%q", rec.Code, rec.Header().Get(`Allow`))
	}
}

func TestPageAsksForTheSteeredRate(t *testing.T) {
	srv, _ := testServerWithDebug(t, log.New(io.Discard, ``, 0), `--decoder-diag`, t.TempDir()+`/`)
	rec := httptest.NewRecorder()
	srv.mux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, `/f/`, nil))
	if !strings.Contains(rec.Body.String(), streamRatePath) {
		t.Errorf("the page does not ask %s", streamRatePath)
	}
}

// In developer mode the page and its workers log, and the frames that the
// scanner takes are stored.
func TestDebugPageInBrowser(t *testing.T) {
	var logs bytes.Buffer
	frames := t.TempDir()
	srv, dir := testServerWithDebug(t, log.New(&logs, ``, 0), `--browser-log`,
		`--store-frames`, frames+`/`, `--decoder-diag`, t.TempDir()+`/`)
	checkPageInBrowser(t, srv, dir, `localStorage.setItem('serve.developer', '1')`)
	for _, want := range []string{`browser message="page ready`, `browser message="worker wasm ready`} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("no %s in the log", want)
		}
	}
	if stored, _ := filepath.Glob(frames + `/*.png`); len(stored) == 0 {
		t.Error("no frame was stored")
	}
}
