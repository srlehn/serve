package main

import (
	"bytes"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Every file that the page or one of its workers asks for by a fixed path
// is there.
func TestPageAssetsAreServed(t *testing.T) {
	srv, _ := testServer(t)
	mux := srv.mux()
	asset := regexp.MustCompile(`["'](/(?:\.serve/)?[\w.]+\.(?:css|js|wasm|svg|ico|png))["'?]`)
	seen := map[string]bool{`/f/`: true}
	for paths := []string{`/f/`}; len(paths) > 0; paths = paths[1:] {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, paths[0], nil))
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Errorf("%s: status %d with %d bytes", paths[0], rec.Code, rec.Body.Len())
		}
		if filepath.Ext(paths[0]) == `.wasm` {
			continue
		}
		for _, match := range asset.FindAllStringSubmatch(rec.Body.String(), -1) {
			if path := match[1]; !seen[path] {
				seen[path] = true
				paths = append(paths, path)
			}
		}
	}
	for _, path := range []string{`/style.css`, `/.serve/icon.svg`, `/.serve/icon.ico`, `/.serve/icon.png`, `/qrworker.js`, `/jabworker.js`, `/wasm_exec.js`, `/qrstream.wasm`, `/jabstream.wasm`} {
		if !seen[path] {
			t.Errorf("nothing asks for %s", path)
		}
	}
}

// The page works in a real browser: senders, scanner, recovery of the
// decoder and uploads. It runs only where SERVE_TEST_BROWSER has the
// command of a Chromium, with flags if it needs any, because starting one
// is much for every test run. The camera is the browser's fake one.
func TestPageInBrowser(t *testing.T) {
	srv, dir := testServer(t)
	checkPageInBrowser(t, srv, dir, ``)
}

// checkPageInBrowser puts script before those of the page.
func checkPageInBrowser(t *testing.T, srv *server, dir, script string) {
	t.Helper()
	command := strings.Fields(os.Getenv(`SERVE_TEST_BROWSER`))
	if len(command) == 0 {
		t.Skip(`SERVE_TEST_BROWSER names no browser`)
	}
	if err := os.WriteFile(filepath.Join(dir, `file.txt`), []byte(`text`), 0o644); err != nil {
		t.Fatal(err)
	}
	// incompressible, so that its stream has many codes
	large := make([]byte, 64<<10)
	rand.NewChaCha8([32]byte{}).Read(large)
	if err := os.WriteFile(filepath.Join(dir, `large.bin`), large, 0o644); err != nil {
		t.Fatal(err)
	}
	check, err := os.ReadFile(`testdata/page_check.js`)
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan string, 1)
	served := srv.mux()
	mux := http.NewServeMux()
	mux.HandleFunc(`/f/{$}`, func(w http.ResponseWriter, req *http.Request) {
		rec := httptest.NewRecorder()
		served.ServeHTTP(rec, req)
		w.Header().Set(`Content-Type`, rec.Header().Get(`Content-Type`))
		page := bytes.Replace(rec.Body.Bytes(), []byte(`<body>`), []byte(`<body><script>`+script+`</script>`), 1)
		w.Write(bytes.Replace(page, []byte(`</body>`), []byte(`<script src="/page_check.js"></script></body>`), 1))
	})
	mux.HandleFunc(`/page_check.js`, serveStatic(`text/javascript`, check))
	mux.HandleFunc(`/page_check/result`, func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		result <- string(body)
	})
	mux.HandleFunc(`/nowasm/jabworker.js`, serveStatic(`text/javascript`, bytes.ReplaceAll(jabWorker, []byte(`/jabstream.wasm`), []byte(`/missing.wasm`))))
	mux.Handle(`/`, served)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	browser := exec.Command(command[0], append(command[1:],
		`--headless=new`, `--user-data-dir=`+t.TempDir(), `--no-first-run`,
		`--use-fake-device-for-media-stream`, `--use-fake-ui-for-media-stream`, ts.URL+filesPath)...)
	// Wait returns once every process that could write here is gone, and
	// with them those that still write to the profile directory.
	var output bytes.Buffer
	browser.Stderr = &output
	browser.WaitDelay = 10 * time.Second
	if err := browser.Start(); err != nil {
		t.Fatal(err)
	}
	stop := sync.OnceFunc(func() {
		browser.Process.Signal(syscall.SIGTERM)
		browser.Wait()
	})
	defer stop()
	select {
	case lines := <-result:
		for line := range strings.Lines(lines) {
			if line = strings.TrimSpace(line); strings.HasPrefix(line, `ok `) {
				t.Log(line)
			} else {
				t.Error(line)
			}
		}
	case <-time.After(time.Minute):
		stop()
		t.Fatalf("the page did not report; the browser says:\n%s", output.String())
	}
}
