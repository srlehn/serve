//go:build serve_debug

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"github.com/srlehn/serve/internal/fieldtest"
	"github.com/srlehn/serve/jabstream"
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

func readJSONLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []map[string]any
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var line map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &line); err != nil {
			t.Fatalf("%s: %v in %q", path, err, scanner.Text())
		}
		out = append(out, line)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDecoderDiagLogsEachSymbol(t *testing.T) {
	diag := t.TempDir()
	srv, dir := testServerWithDebug(t, log.New(io.Discard, ``, 0), `--decoder-diag`, diag+`/`)
	if err := os.WriteFile(filepath.Join(dir, `f.bin`), streamData(), 0o644); err != nil {
		t.Fatal(err)
	}
	barcodeStreamFrames(t, srv.jab, `/jab/f.bin?fps=60`, 3)
	barcodeStreamFrames(t, srv.jab, `/jab/f.bin`, 1)
	logs, err := filepath.Glob(diag + `/*-display.jsonl`)
	if err != nil || len(logs) != 1 {
		t.Fatalf("display logs: %v, %v", logs, err)
	}
	events := readJSONLines(t, logs[0])
	var got []string
	for _, e := range events {
		switch e[`event`] {
		case `start`:
			got = append(got, fmt.Sprintf(`start %v first=%v steered=%v`, e[`stream`], e[`first`], e[`steered`]))
		case `symbol`:
			got = append(got, fmt.Sprintf(`symbol %v seq=%v`, e[`stream`], e[`seq`]))
		default:
			got = append(got, fmt.Sprintf(`%v %v`, e[`event`], e[`stream`]))
		}
		if _, ok := e[`t`].(float64); !ok {
			t.Errorf("event %v has no time", e)
		}
	}
	base := jabPartsPerFrame(t, jabstream.Plan{})
	want := []string{
		`start 1 first=0 steered=false`, `symbol 1 seq=0`,
		fmt.Sprintf(`symbol 1 seq=%d`, base), fmt.Sprintf(`symbol 1 seq=%d`, 2*base), `end 1`,
		fmt.Sprintf(`start 2 first=%d steered=true`, 3*base), fmt.Sprintf(`symbol 2 seq=%d`, 3*base), `end 2`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("display log:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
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
	if got := logs.String(); !strings.Contains(got, "browser message=\"scanner ready\"\nbrowser message=\"forged line\"\n") || strings.Contains(got, "\nforged line") {
		t.Fatalf("browser log was not safely quoted: %q", got)
	}

	req = httptest.NewRequest(http.MethodPost, `http://serve.test/log`, strings.NewReader(`cross origin`))
	req.Header.Set(`Origin`, `https://other.test`)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin log status = %d, want 403", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, `http://serve.test/log`, strings.NewReader(strings.Repeat(`x`, 1<<20)))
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
	if !strings.Contains(rec.Body.String(), fieldtest.RatePath) {
		t.Errorf("the page does not ask %s", fieldtest.RatePath)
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

// An app on the cable leads runs and sends records and results, but gets no
// files, and leaves none that anything would run.
func TestCableHasNoFiles(t *testing.T) {
	script := filepath.Join(t.TempDir(), `runs.json`)
	if err := os.WriteFile(script, []byte(`{"seconds": 1, "sender": {"module": 2, "area": "61x45", "fps": 10}, "runs": [{"name": "one"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	data, lists := t.TempDir()+`/`, t.TempDir()
	if err := os.WriteFile(filepath.Join(lists, `phone.json`), []byte(`{"runs": []}`), 0o644); err != nil {
		t.Fatal(err)
	}
	srv, dir := testServerWithDebug(t, log.New(io.Discard, ``, 0), `--browser-log`, `--decoder-diag`, data,
		`--store-frames`, data, `--run-script`, script, `--run-lists`, lists)
	if err := os.WriteFile(filepath.Join(dir, `f.txt`), []byte(`text`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		req   *http.Request
		there bool
	}{
		{httptest.NewRequest(http.MethodGet, `/run/step?run=x&after=0`, nil), true},
		{httptest.NewRequest(http.MethodPost, `/run/join`, strings.NewReader(`{}`)), true},
		{httptest.NewRequest(http.MethodGet, fieldtest.ListsPath, nil), true},
		{httptest.NewRequest(http.MethodPost, fieldtest.LogPath, strings.NewReader(`x`)), true},
		{httptest.NewRequest(http.MethodPost, fieldtest.RecordsPath, strings.NewReader(`{}`)), true},
		{httptest.NewRequest(http.MethodPost, fieldtest.FramesPath, nil), true},
		{httptest.NewRequest(http.MethodGet, `/`, nil), false},
		{httptest.NewRequest(http.MethodGet, `/f/`, nil), false},
		{httptest.NewRequest(http.MethodGet, `/f/f.txt`, nil), false},
		{httptest.NewRequest(http.MethodGet, `/jab/f.txt`, nil), false},
		{httptest.NewRequest(http.MethodGet, `/qr/f.txt`, nil), false},
		{httptest.NewRequest(http.MethodGet, `/.serve/archive?path=.`, nil), false},
	} {
		rec := httptest.NewRecorder()
		srv.cableHandler().ServeHTTP(rec, tt.req)
		if there := rec.Code != http.StatusNotFound; there != tt.there {
			t.Errorf("%s %s over the cable: %d", tt.req.Method, tt.req.URL.Path, rec.Code)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, `folder`), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		target, name string
		want         int
	}{
		{`/upload?replace=false`, `run.zip`, http.StatusNoContent},
		{`/upload?replace=false`, `run.zip`, http.StatusConflict},
		{`/upload?replace=true`, `run.zip`, http.StatusConflict},
		{`/upload`, `run.zip`, http.StatusConflict},
		{`/upload?dir=folder&replace=false`, `other.zip`, http.StatusNoContent},
		{`/upload?replace=false`, `GNUmakefile`, http.StatusBadRequest},
		{`/upload?replace=false`, `f.txt`, http.StatusBadRequest},
	} {
		rec := httptest.NewRecorder()
		srv.cableHandler().ServeHTTP(rec, uploadRequest(t, tt.target, tt.name, []byte(tt.target)))
		if rec.Code != tt.want {
			t.Errorf("%s of %s over the cable: %d, want %d", tt.target, tt.name, rec.Code, tt.want)
		}
	}
	for name, want := range map[string]string{`run.zip`: `/upload?replace=false`, `other.zip`: `/upload?dir=folder&replace=false`, `f.txt`: `text`} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); string(got) != want {
			t.Errorf("%s has %q, %v", name, got, err)
		}
	}
	if left, _ := os.ReadDir(filepath.Join(dir, `folder`)); len(left) != 0 {
		t.Errorf("the folder has %v", left)
	}
	if _, err := os.Stat(filepath.Join(dir, `GNUmakefile`)); err == nil {
		t.Error("the app left a GNUmakefile")
	}
}

func TestListsForAnApp(t *testing.T) {
	lists := t.TempDir()
	if err := os.WriteFile(filepath.Join(lists, `phone.json`), []byte(`{"runs": []}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for want, args := range map[int][]string{http.StatusOK: {`--run-lists`, lists}, http.StatusNotFound: nil} {
		srv, _ := testServerWithDebug(t, log.New(io.Discard, ``, 0), args...)
		rec := httptest.NewRecorder()
		srv.mux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fieldtest.ListsPath, nil))
		if rec.Code != want || want == http.StatusOK && !strings.Contains(rec.Body.String(), `"name":"phone"`) {
			t.Errorf("with %q: %d %s", args, rec.Code, rec.Body)
		}
	}
}

// The page for a phone without the app finds the scanner of the served page.
func TestScanPageOfADebugServe(t *testing.T) {
	script := filepath.Join(t.TempDir(), `runs.json`)
	if err := os.WriteFile(script, []byte(`{"seconds": 1, "sender": {"module": 2, "area": "61x45", "fps": 10}, "runs": [{"name": "one"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	srv, _ := testServerWithDebug(t, log.New(io.Discard, ``, 0), `--decoder-diag`, t.TempDir()+`/`, `--run-script`, script)
	for path, want := range map[string]string{`/run/scan`: `/run/scanner.js`, `/run/scanner.js`: `importScripts('/jabworker.js')`, `/jabworker.js`: `/jabstream.wasm`} {
		rec := httptest.NewRecorder()
		srv.mux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %.200s", path, rec.Code, rec.Body)
		}
	}
}
