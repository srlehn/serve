package fieldtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFieldsKeep(t *testing.T) {
	for name, test := range map[string]struct{ in, want, left string }{
		`all listed`:       {`{"app": "browser", "camera": {"lens": "ultra", "fps": 30.0}}`, `{"app":"browser","camera":{"fps":30.0,"lens":"ultra"}}`, `[]`},
		`others`:           {`{"name": "Ann's phone", "app": "1.0", "camera": {"label": "x"}}`, `{"app":"1.0","camera":{}}`, `[camera.label name]`},
		`no object inside`: {`{"camera": "Ann's camera"}`, `{"camera":null}`, `[camera]`},
		`null inside`:      {`{"camera": null}`, `{"camera":null}`, `[]`},
		`no object`:        {`["Ann"]`, `[null]`, `[]`},
		`an object`:        {`{"app": {"owner": "Ann"}, "screen": [390, [{"owner": "Ann"}]]}`, `{"app":null,"screen":[390,[null]]}`, `[app screen]`},
		`below a setting`:  {`{"settings": {"zoom": {"values": [1, 2.50], "for": "Ann"}, "Ann": {"min": 1}}}`, `{"settings":{"zoom":{"values":[1,2.50]}}}`, `[settings.Ann settings.zoom.for]`},
	} {
		var logged bytes.Buffer
		d := NewDiag(t.TempDir()+`/`, log.New(&logged, ``, 0))
		if kept := d.keep(joinFields, `join`, json.RawMessage(test.in)); string(kept) != test.want {
			t.Errorf("%s: %s", name, kept)
		}
		var value any
		if err := json.Unmarshal([]byte(test.in), &value); err != nil {
			t.Fatal(err)
		}
		if _, left := joinFields.keep(value, ``); fmt.Sprint(left) != test.left {
			t.Errorf("%s: left out %v", name, left)
		}
	}
}

func TestBrowserName(t *testing.T) {
	for agent, want := range map[string]string{
		`Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) FxiOS/162.1.1 Mobile/15E148 Safari/605.1.15`:                      `FxiOS/162, iPhone OS 18`,
		`Mozilla/5.0 (iPad; CPU OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.5 Mobile/15E148 Safari/604.1`:                                   `Safari/18, iPad OS 18`,
		`Mozilla/5.0 (Linux; Android 14; SM-S918B Build/UP1A.231005.007; wv) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/130.0.6723.58 Mobile Safari/537.36`: `Chrome/130, Android 14`,
		`Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) SamsungBrowser/26.0 Chrome/122.0.0.0 Mobile Safari/537.36`:                              `SamsungBrowser/26, Android 10`,
		`Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0`:                                                                                           `Firefox/133, Linux`,
		`JABCode/1 CFNetwork/3896.200.61 Darwin/27.2.0`: `JABCode/1, Darwin/27`,
		`Ann's own browser`:                             `other, other`,
		``:                                              `other, other`,
	} {
		if got := browserName(agent); got != want {
			t.Errorf("%s: %s, want %s", agent, got, want)
		}
	}
}

// Whatever a phone adds to its reports, the files have only what is listed, and
// the log tells once that there was more.
func TestReportsStoreListedFields(t *testing.T) {
	dir := t.TempDir()
	var logged bytes.Buffer
	d := NewDiag(dir+`/`, log.New(&logged, ``, 0))
	mux := http.NewServeMux()
	d.Register(mux)
	record := `{"frame": 1, "outcome": "none", "phase": 0.25, "decoder": {"side": [41, 69], "owner": "Ann", "docked": [{"read": true, "at": "Ann's"}]}, "owner": "Ann"}` + "\n"
	for range 2 {
		answer := httptest.NewRecorder()
		mux.ServeHTTP(answer, httptest.NewRequest(http.MethodPost, RecordsPath, strings.NewReader(record+record)))
		if answer.Code != http.StatusNoContent {
			t.Fatalf("status %d: %s", answer.Code, answer.Body)
		}
	}
	stored, err := os.ReadFile(d.decoderPath)
	want := strings.Repeat(`{"decoder":{"docked":[{"read":true}],"side":[41,69]},"frame":1,"outcome":"none","phase":0.25}`+"\n", 4)
	if err != nil || string(stored) != want {
		t.Errorf("stored %s, %v", stored, err)
	}
	got := logged.String()
	for _, name := range []string{`"record owner"`, `"record decoder.owner"`, `"record decoder.docked.at"`} {
		if strings.Count(got, name) != 1 || strings.Contains(got, `Ann`) {
			t.Errorf("logged %s", got)
		}
	}
	for i := range 2 * maxLeftOut {
		d.keep(recordFields, `record`, fmt.Appendf(nil, `{"made up %d": 1}`, i))
	}
	if lines := strings.Count(logged.String(), "\n"); lines != maxLeftOut {
		t.Errorf("made-up names wrote %d lines", lines)
	}
}

func TestRunStoresListedFields(t *testing.T) {
	rt := newRunTest(t, false, testRunLimits)
	rt.post(`/run/display`, `{"page": "a", "width": 1920, "height": 1080, "fullscreen": true, "user_agent": "Ann's browser"}`)
	status, joined := rt.post(`/run/join`, strings.Replace(testPhone, `{`, `{"ios": "27.2.1", "name": "Ann's phone", `, 1))
	if status != http.StatusOK {
		t.Fatal(status, joined)
	}
	rt.runs.Close()
	logs, _ := filepath.Glob(rt.diag + `/*-run.jsonl`)
	if len(logs) != 1 {
		t.Fatal(logs)
	}
	data, err := os.ReadFile(logs[0])
	if err != nil || !bytes.Contains(data, []byte(`"ios":"27.2.1"`)) || !bytes.Contains(data, []byte(`"browser":"other, other"`)) || bytes.Contains(data, []byte(`Ann`)) {
		t.Errorf("the log of the run: %s, %v", data, err)
	}
}
