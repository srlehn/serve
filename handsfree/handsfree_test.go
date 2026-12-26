package handsfree

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const script = `{"seconds": 1, "sender": {"colors": 8, "module": 1, "version": 6, "fps": 10}, "capture": {"frames": 1}, "runs": [{"name": "one"}]}`

// An app leads a run from its start to its end, and the files are where
// those of "make serve" are.
func TestRunOfAnApp(t *testing.T) {
	dir := t.TempDir()
	address := `http://192.168.0.7:8000/`
	asked := 0
	c, err := New(Options{
		Load:    func() any { asked++; return map[string]int{`asked`: asked} },
		Script:  func() ([]byte, error) { return []byte(script), nil },
		Dir:     dir,
		Address: func() string { return address },
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(c)
	defer ts.Close()
	request := func(method, path, body string) (*http.Response, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, data
	}

	if resp, page := request(http.MethodGet, `/run/?embedded`, ``); resp.StatusCode != http.StatusOK || !strings.Contains(string(page), `/run/codes`) {
		t.Errorf("page: %s", resp.Status)
	}
	if resp, code := request(http.MethodGet, `/qrurl?path=/`, ``); resp.StatusCode != http.StatusOK {
		t.Errorf("address: %s", resp.Status)
	} else if _, err := png.Decode(strings.NewReader(string(code))); err != nil {
		t.Errorf("address: %v", err)
	}
	address = ``
	if resp, _ := request(http.MethodGet, `/qrurl?path=/`, ``); resp.StatusCode != http.StatusNotFound {
		t.Errorf("no address: %s", resp.Status)
	}

	request(http.MethodPost, `/run/display`, `{"page": "a", "width": 1000, "height": 1000, "fullscreen": true}`)
	_, data := request(http.MethodPost, `/run/join`, `{"captures": {"frames": {"min": 0, "max": 9}}}`)
	var joined struct {
		Run   string
		Steps int
	}
	if err := json.Unmarshal(data, &joined); err != nil || joined.Steps != 1 {
		t.Fatalf("join: %s %v", data, err)
	}
	request(http.MethodGet, `/run/step?after=0&run=`+joined.Run, ``)
	// the answer waits until the page has shown a code
	ready := make(chan error, 1)
	go func() {
		resp, err := http.Post(ts.URL+`/run/ready`, `application/json`, strings.NewReader(fmt.Sprintf(`{"run": %q, "step": 1}`, joined.Run)))
		if err == nil {
			err = resp.Body.Close()
		}
		ready <- err
	}()
	// the page asks until it gets the codes, and shows some of them
	for after := `0`; ; {
		ctx, cancel := context.WithCancel(t.Context())
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+`/run/codes?page=a&after=`+after, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		after = resp.Header.Get(`Run-Show`)
		stream := resp.Header.Get(`Run-Stream`)
		if stream == `` { // the still code before the step
			cancel()
			resp.Body.Close()
			continue
		}
		if _, err := io.ReadFull(resp.Body, make([]byte, 1000)); err != nil {
			t.Fatal(err)
		}
		request(http.MethodPost, `/run/shown`, fmt.Sprintf(`{"show": %s, "stream": %s, "codes": [[0, 1.5]]}`, after, stream))
		cancel()
		resp.Body.Close()
		break
	}
	if err := <-ready; err != nil {
		t.Fatal(err)
	}
	request(http.MethodPost, `/run/result`, fmt.Sprintf(`{"run": %q, "step": 1}`, joined.Run))
	request(http.MethodPost, `/diag`, `{"outcome": "finder"}`)
	request(http.MethodPost, `/log`, `a word of the app`)
	c.Close()
	if _, data := request(http.MethodGet, `/run/step?after=0&run=`+joined.Run, ``); !strings.Contains(string(data), `closed`) {
		t.Errorf("the run goes on after Close: %s", data)
	}
	// the pictures come after the end
	if resp, data := request(http.MethodPost, `/framestore?w=1&h=1&step=1`, `rgba`); resp.StatusCode != http.StatusNoContent {
		t.Errorf("picture: %s %s", resp.Status, data)
	}
	for _, name := range []string{`diag/*-run.jsonl`, `diag/*-display.jsonl`, `diag/*-decoder.jsonl`, `frames/*.png`, `frames/frames.jsonl`, `log/serve_session_*.log`} {
		if files, _ := filepath.Glob(filepath.Join(dir, name)); len(files) != 1 {
			t.Errorf("%s: %v, want one file", name, files)
		}
	}
	files, _ := filepath.Glob(filepath.Join(dir, `diag/*-run.jsonl`))
	log, err := os.ReadFile(files[0])
	if want := `"provider":[{"asked":1},{"asked":2}]`; err != nil || !strings.Contains(string(log), want) {
		t.Errorf("the log of the run has no %s, %v:\n%s", want, err, log)
	}
}

func TestNewRefusesWhatCannotRun(t *testing.T) {
	address := func() string { return `` }
	good := func() ([]byte, error) { return []byte(script), nil }
	for name, options := range map[string]Options{
		`nothing`:       {},
		`no directory`:  {Script: good, Address: address},
		`no address`:    {Script: good, Dir: t.TempDir()},
		`broken script`: {Script: func() ([]byte, error) { return []byte(`{`), nil }, Dir: t.TempDir(), Address: address},
		`no script`:     {Script: func() ([]byte, error) { return nil, errors.New(`none`) }, Dir: t.TempDir(), Address: address},
	} {
		if _, err := New(options); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
