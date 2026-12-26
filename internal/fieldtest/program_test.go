package fieldtest

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/srlehn/serve/internal/runfile"
	"github.com/srlehn/serve/internal/webui"
	"github.com/srlehn/serve/jabstream"
)

const pageRunScript = `{"seconds": 6, "sender": {"colors": 8, "ecc": 3, "area": "61x45", "module": 2.5, "fps": 10}, "runs": [
	{"name": "both", "sets": [{"sender.encoder": "page"}]}]}`

func testPrograms(t *testing.T) (encoder, scanner *Program) {
	t.Helper()
	var program bytes.Buffer
	w := gzip.NewWriter(&program)
	w.Write([]byte(`program`))
	w.Close()
	assets, err := json.Marshal(webui.PageAssets{Loader: `// loader`, Modules: map[string]webui.PageModule{
		`send`: {Wasm: program.Bytes(), Worker: `// worker`}, `jab`: {Wasm: program.Bytes(), Worker: `// scanner`}}})
	if err != nil {
		t.Fatal(err)
	}
	encoder, scanner, err = Programs([]byte(`<script>const offlineAssets = ` + string(assets) + `; more()</script>`))
	if err != nil {
		t.Fatal(err)
	}
	return encoder, scanner
}

func TestProgramsNeedsSenderAndScanner(t *testing.T) {
	for _, page := range []string{``, `<html></html>`, `const offlineAssets = {`, `const offlineAssets = {"loader": "", "modules": {"jab": {}}};`, `const offlineAssets = {"loader": "", "modules": {"send": {}}};`} {
		if _, _, err := Programs([]byte(page)); err == nil {
			t.Errorf("%q has both", page)
		}
	}
}

// The page for a phone without the app is there only with a scanner for it.
func TestScanPage(t *testing.T) {
	_, packed := testPrograms(t)
	for name, test := range map[string]struct {
		scanner *Program
		want    map[string]string // parts of the answers, or nothing for 404
	}{
		// an app looks for the mark of the page to find serve
		`none`:   {nil, map[string]string{``: `<meta name="serve-page" content="run">`, `scan`: ``, `scanner.js`: ``, `scanner.wasm`: ``}},
		`packed`: {packed, map[string]string{`scan`: `/run/scanner.js`, `scanner.js`: `// scanner`, `scanner.wasm`: `program`}},
		`served`: {ServedScanner(`/jabworker.js`), map[string]string{`scan`: `/run/scanner.js`, `scanner.js`: `'/jabworker.js'`, `scanner.wasm`: ``}},
	} {
		t.Run(name, func(t *testing.T) {
			rt := newRunTest(t, false, testRunLimits)
			rt.runs.Scanner = test.scanner
			mux := http.NewServeMux()
			rt.runs.Register(mux)
			ts := httptest.NewServer(mux)
			defer ts.Close()
			for path, want := range test.want {
				resp, err := http.Get(ts.URL + `/run/` + path)
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(resp.Body)
				resp.Body.Close()
				if err != nil || (resp.StatusCode == http.StatusOK) != (want != ``) || !strings.Contains(string(body), want) {
					t.Errorf("%s: %v, status %d, %.200s", path, err, resp.StatusCode, body)
				}
			}
		})
	}
}

// The page gets what it needs to make the same file as serve, for the still
// code and for the codes, and the log is as for codes that serve makes.
func TestPageMakesTheCodes(t *testing.T) {
	rt := newRunTest(t, false, testRunLimits)
	rt.runs.Encoder, _ = testPrograms(t)
	mux := http.NewServeMux()
	rt.runs.Register(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()
	rt.url = ts.URL
	get := func(path string) (*http.Response, string) {
		t.Helper()
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, string(body)
	}

	// no page loads the encoder for a script that does without
	if resp, _ := get(`/run/encoder.js`); resp.StatusCode != http.StatusNotFound {
		t.Errorf("encoder.js: status %d", resp.StatusCode)
	}
	if err := os.WriteFile(rt.script, []byte(pageRunScript), 0o644); err != nil {
		t.Fatal(err)
	}
	display := func(more string) {
		t.Helper()
		if status, answer := rt.post(`/run/display`, `{"page": "a", "width": 1920, "height": 1080, "fullscreen": true`+more+`}`); status != http.StatusOK {
			t.Fatalf("display: %d %v", status, answer)
		}
	}
	for more, want := range map[string]string{``: `has not loaded it yet`, `, "encoder_error": "no memory"`: `no memory`} {
		display(more)
		if status, answer := rt.post(`/run/join`, testPhone); status != http.StatusConflict || !strings.Contains(answer[`reason`].(string), want) {
			t.Errorf("join of a page without an encoder: %d %v", status, answer)
		}
	}
	if _, script := get(`/run/encoder.js`); !strings.HasPrefix(script, `// loader`) || !strings.Contains(script, `// worker`) {
		t.Errorf("encoder.js: %s", script)
	}
	if resp, program := get(`/run/encoder.wasm`); resp.Header.Get(`Content-Type`) != `application/wasm` || !resp.Uncompressed || program != `program` {
		t.Errorf("encoder.wasm: %v %q", resp.Header, program)
	}

	// a join waits for a page that still loads the encoder
	display(``)
	rt.runs.mu.Lock()
	rt.runs.limits.encoderWait = 10 * time.Second
	rt.runs.mu.Unlock()
	time.AfterFunc(300*time.Millisecond, func() { display(`, "encoder": true`) })
	status, joined := rt.post(`/run/join`, testPhone)
	if status != http.StatusOK {
		t.Fatalf("join: %d %v", status, joined)
	}
	run := joined[`run`].(string)
	rt.next(run, 0)
	job := func() (string, string, pageJob) {
		t.Helper()
		resp, body := get(`/run/codes?after=0&page=a`)
		var job pageJob
		if err := json.Unmarshal([]byte(body), &job); err != nil || resp.Header.Get(`Content-Type`) != `application/json` || resp.Header.Get(`Run-Module`) != `2.5` {
			t.Fatalf("%v: %v %s", err, resp.Header, body)
		}
		return resp.Header.Get(`Run-Show`), resp.Header.Get(`Run-Stream`), job
	}
	_, _, still := job()
	if !still.Still || still.Then == nil || still.Then.Still || still.Seed == still.Then.Seed {
		t.Fatalf("the still code's job is %+v", still)
	}
	begun := make(chan int, 1)
	go func() {
		status, _ := rt.post(`/run/ready`, fmt.Sprintf(`{"run": %q, "step": 1, "refused": {}}`, run))
		begun <- status
	}()
	var show, stream string
	var codes pageJob
	for codes.FileID == `` {
		show, stream, codes = job()
	}
	if codes.Seed != still.Then.Seed || codes.Size != still.Then.Size || codes.Still {
		t.Errorf("the page prepares %+v and then makes %+v", still.Then, codes)
	}
	seed, err := runfile.ParseSeed(codes.Seed)
	if err != nil {
		t.Fatal(err)
	}
	file, err := seed.Bytes(codes.Size)
	if err != nil {
		t.Fatal(err)
	}
	made, err := jabstream.Encode(runfile.Name, file, &jabstream.Options{Fountain: true, Test: codes.Test,
		Plan: jabstream.Plan{Colors: codes.Colors, ECC: codes.ECC, Area: image.Pt(codes.Area[0], codes.Area[1])}})
	if err != nil {
		t.Fatal(err)
	}
	if id := fmt.Sprintf(`%08x`, made.FileID()); id != codes.FileID {
		t.Errorf("the page makes the file %s, serve %s", id, codes.FileID)
	}
	rt.post(`/run/shown`, fmt.Sprintf(`{"show": %s, "stream": %s, "codes": [[0, 1.5]], "encode_ms": [7.5], "no_gpu": "none"}`, show, stream))
	if status := <-begun; status != http.StatusOK {
		t.Errorf("ready: status %d", status)
	}
	rt.post(`/run/result`, fmt.Sprintf(`{"run": %q, "step": 1}`, run))
	var logged []string
	for _, event := range rt.events() {
		switch event[`event`] {
		case `begin`:
			logged = append(logged, fmt.Sprintf(`begin %v %v`, event[`file_id`], event[`on_screen`]))
		case `shown`:
			logged = append(logged, fmt.Sprintf(`shown %v %v %v`, event[`stream`], event[`encode_ms`], event[`no_gpu`]))
		}
	}
	if want := []string{`shown ` + stream + ` [7.5] none`, `begin ` + codes.FileID + ` true`}; fmt.Sprint(logged) != fmt.Sprint(want) {
		t.Errorf("the run's log has %q, want %q", logged, want)
	}
	rt.runs.Close()
	streams, _ := filepath.Glob(rt.diag + `/*-display.jsonl`)
	if len(streams) != 1 {
		t.Fatalf("display logs: %v", streams)
	}
	data, err := os.ReadFile(streams[0])
	if err != nil || !strings.Contains(string(data), `"file_id":"`+codes.FileID+`"`) {
		t.Errorf("%v, the display log lacks the stream: %s", err, data)
	}
}
