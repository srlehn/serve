package fieldtest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/srlehn/serve/internal/webui"
	"github.com/srlehn/serve/jabstream"
	"github.com/srlehn/serve/jabstream/receive"
)

const testRunScript = `{
	"seconds": 6, "repeat": 2, "order": "mirror",
	"sender": {"colors": 8, "ecc": 3, "quiet": 1, "single": 0, "area": "61x45", "fps": 10},
	"phone": {"focus": "held"},
	"runs": [
		{"name": "rate", "sender": {"module": 2.5}, "vary": {"sender.fps": [5, 7.5, 10], "phone.route": ["auto", "cpu"]}},
		{"name": "large", "repeat": 1, "sets": [{"sender.module": 2, "sender.colors": 4}, {"sender.module": 40, "phone.route": "cpu"}]},
		{"name": "pictures", "repeat": 1, "sender": {"module": 2}, "capture": {"frames": 20}}
	]
}`

const testPhone = `{"device": "test", "settings": {
	"route": {"values": ["auto", "gpu", "cpu"]}, "focus": {"values": ["auto", "held"]}, "exposure_ms": {"min": 0, "max": 33}},
	"captures": {"frames": {"min": 0, "max": 100}}}`

func TestParseRunScript(t *testing.T) {
	plans, err := parseRunScript([]byte(testRunScript))
	if err != nil {
		t.Fatal(err)
	}
	if len(plans) != 3 || len(plans[0].cases) != 6 || plans[0].repeat != 2 || plans[1].repeat != 1 {
		t.Fatalf("plans = %+v", plans)
	}
	if got := plans[0].cases[0]; got.Seconds != 6 || got.Phone[`focus`] != `held` || got.Phone[`route`] != `auto` || got.Sender.Get(`fps`) != `5` || got.Needs != [2]int{163, 123} {
		t.Errorf("first case = %+v", got)
	}
	if sets := plans[1].cases; len(sets) != 2 || sets[0].Sender.Get(`colors`) != `4` || sets[1].Sender.Get(`colors`) != `8` || sets[1].Phone[`route`] != `cpu` {
		t.Errorf("sets = %+v", sets)
	}
	steps := plans[0].order(7)
	if len(steps) != 12 {
		t.Fatalf("order has %d steps, want 12", len(steps))
	}
	back := slices.Clone(steps[6:])
	slices.Reverse(back)
	if !slices.Equal(steps[:6], back) {
		t.Errorf("the second pass %v does not mirror the first %v", steps[6:], steps[:6])
	}
	if !slices.Equal(slices.Sorted(slices.Values(steps[:6])), []int{0, 1, 2, 3, 4, 5}) {
		t.Errorf("the first pass %v lacks a case", steps[:6])
	}
	for name, script := range map[string]string{
		`no runs`:             `{"seconds": 6}`,
		`unknown key`:         strings.Replace(testRunScript, `"seconds"`, `"second"`, 1),
		`unknown setting`:     strings.Replace(testRunScript, `"ecc": 3`, `"ecc_level": 3`, 1),
		`bad value`:           strings.Replace(testRunScript, `"colors": 8`, `"colors": 9`, 1),
		`unknown encoder`:     strings.Replace(testRunScript, `"colors": 8`, `"encoder": "phone", "colors": 8`, 1),
		`no module`:           strings.Replace(testRunScript, `"sender": {"module": 2.5}, "vary"`, `"vary"`, 1),
		`module too small`:    strings.Replace(testRunScript, `"module": 2.5`, `"module": 0.5`, 1),
		`area left open`:      strings.Replace(testRunScript, `"area": "61x45", `, ``, 1),
		`vary without a side`: strings.Replace(testRunScript, `"sender.fps"`, `"fps"`, 1),
		`sets and vary`:       strings.Replace(testRunScript, `"sets"`, `"vary": {"sender.fps": [5]}, "sets"`, 1),
		`vary without values`: strings.Replace(testRunScript, `[5, 7.5, 10]`, `[]`, 1),
		`unknown optional`:    strings.Replace(testRunScript, `"seconds": 6`, `"seconds": 6, "optional": ["zoom"]`, 1),
		`bad order`:           strings.Replace(testRunScript, `"mirror"`, `"up"`, 1),
		`no time`:             strings.Replace(testRunScript, `"seconds": 6`, `"seconds": 0`, 1),
		`name with a slash`:   strings.Replace(testRunScript, `"name": "rate"`, `"name": "a/b"`, 1),
		`a name twice`:        strings.Replace(testRunScript, `"name": "large"`, `"name": "rate"`, 1),
		`endless repeats`:     strings.Replace(testRunScript, `"repeat": 2`, `"repeat": 4611686018427387904`, 1),
		`endless combinations`: fmt.Sprintf(`{"seconds": 1, "sender": {"module": 2, "version": 6, "fps": 10}, "runs": [{"name": "one", "vary": {"phone.a": %[1]s, "phone.b": %[1]s, "phone.c": %[1]s, "phone.d": %[1]s, "phone.e": %[1]s}}]}`,
			`[`+strings.Repeat(`1, `, 199)+`1]`),
	} {
		if _, err := parseRunScript([]byte(script)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

var testRunLimits = func() runLimits {
	l := defaultRunLimits
	l.bytes, l.encoderWait = 64<<10, 200*time.Millisecond
	return l
}()

type runTest struct {
	*testing.T
	runs   *Conductor
	url    string
	diag   string
	script string
}

func newRunTest(t *testing.T, pictures bool, limits runLimits) *runTest {
	t.Helper()
	diag := t.TempDir()
	logger := log.New(io.Discard, ``, 0)
	d := NewDiag(diag+`/`, logger)
	script := filepath.Join(t.TempDir(), `script.json`)
	if err := os.WriteFile(script, []byte(testRunScript), 0o644); err != nil {
		t.Fatal(err)
	}
	runs, err := NewConductor(func() ([]byte, error) { return os.ReadFile(script) }, d, &webui.JABStreams{Logger: logger, Watch: d.Watch}, pictures)
	if err != nil {
		t.Fatal(err)
	}
	runs.limits = limits
	mux := http.NewServeMux()
	runs.Register(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return &runTest{T: t, runs: runs, url: ts.URL, diag: diag, script: script}
}

func (rt *runTest) post(path, body string) (int, map[string]any) {
	rt.Helper()
	resp, err := http.Post(rt.url+path, `application/json`, strings.NewReader(body))
	if err != nil {
		rt.Fatal(err)
	}
	return decodeRun(rt.T, resp)
}

func (rt *runTest) next(run string, after int) map[string]any {
	rt.Helper()
	resp, err := http.Get(fmt.Sprintf(`%s/run/step?run=%s&after=%d`, rt.url, run, after))
	if err != nil {
		rt.Fatal(err)
	}
	_, answer := decodeRun(rt.T, resp)
	return answer
}

func decodeRun(t *testing.T, resp *http.Response) (int, map[string]any) {
	t.Helper()
	defer resp.Body.Close()
	var answer map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		t.Fatalf("status %d: %v", resp.StatusCode, err)
	}
	return resp.StatusCode, answer
}

// openPage shows codes as the page does, until the test ends. It passes the
// path of each stream's start on.
func (rt *runTest) openPage(name string, width, height int) <-chan string {
	return rt.openPageUntil(name, width, height, nil)
}

func (rt *runTest) openPageUntil(name string, width, height int, closed <-chan struct{}) <-chan string {
	rt.Helper()
	if status, answer := rt.post(`/run/display`, fmt.Sprintf(`{"page": %q, "width": %d, "height": %d, "fullscreen": true}`, name, width, height)); status != http.StatusOK {
		rt.Fatalf("display: %d %v", status, answer)
	}
	shows := make(chan string, 100)
	ctx, stop := context.WithCancel(rt.Context())
	done := make(chan struct{})
	go func() {
		select {
		case <-closed:
			stop()
		case <-ctx.Done():
		}
	}()
	rt.Cleanup(func() { stop(); <-done })
	go func() {
		defer close(done)
		for after := `0`; ; {
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, rt.url+`/run/codes?page=`+name+`&after=`+after, nil)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return
			}
			if resp.StatusCode == http.StatusConflict || resp.StatusCode == http.StatusServiceUnavailable {
				resp.Body.Close()
				return
			}
			after = resp.Header.Get(`Run-Show`)
			if resp.StatusCode == http.StatusNoContent {
				shows <- `note`
				continue
			}
			kind := `codes module=` + resp.Header.Get(`Run-Module`)
			if resp.Header.Get(`Code-Still`) != `` {
				kind = `still module=` + resp.Header.Get(`Run-Module`)
			}
			shows <- kind
			stream, _ := strconv.Atoi(resp.Header.Get(`Run-Stream`))
			if _, err := io.ReadFull(resp.Body, make([]byte, 1)); err == nil {
				if resp, err := http.Post(rt.url+`/run/shown`, `application/json`, strings.NewReader(fmt.Sprintf(`{"show": %s, "stream": %d, "codes": [[0, 1.5]]}`, after, stream))); err == nil {
					resp.Body.Close()
				}
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}()
	return shows
}

func (rt *runTest) expect(shows <-chan string, want string) {
	rt.Helper()
	select {
	case got := <-shows:
		if got != want {
			rt.Errorf("the page got %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		rt.Fatalf("the page got nothing, want %q", want)
	}
}

func (rt *runTest) events() []map[string]any {
	rt.Helper()
	logs, _ := filepath.Glob(rt.diag + `/*-run.jsonl`)
	if len(logs) != 1 {
		rt.Fatalf("run logs: %v", logs)
	}
	data, err := os.ReadFile(logs[0])
	if err != nil {
		rt.Fatal(err)
	}
	var events []map[string]any
	for line := range bytes.Lines(data) {
		var event map[string]any
		if err := json.Unmarshal(line, &event); err != nil {
			rt.Fatal(err)
		}
		events = append(events, event)
	}
	return events
}

func TestWholeRun(t *testing.T) {
	rt := newRunTest(t, false, testRunLimits)
	if status, answer := rt.post(`/run/join`, testPhone); status != http.StatusConflict || answer[`reason`] == nil {
		t.Fatalf("join without a page: %d %v", status, answer)
	}
	shows := rt.openPage(`a`, 1920, 1080)
	rt.expect(shows, `note`)
	status, joined := rt.post(`/run/join`, testPhone)
	if status != http.StatusOK || joined[`steps`] != 12. || joined[`frames`] != 0. {
		t.Fatalf("join: %d %v", status, joined)
	}
	run := joined[`run`].(string)
	files := make(map[string]bool)
	for n := 1; ; n++ {
		step := rt.next(run, n-1)
		if step[`end`] != nil {
			if step[`end`] != runDone || n != 13 {
				t.Errorf("step %d ends the run: %v", n, step)
			}
			break
		}
		if step[`step`] != float64(n) || step[`seconds`] != 6. || step[`phone`].(map[string]any)[`focus`] != `held` || step[`capture`] != nil {
			t.Fatalf("step %d = %v", n, step)
		}
		rt.expect(shows, `still module=2.5`)
		if n == 3 {
			// a refused step shows no codes
			rt.post(`/run/ready`, fmt.Sprintf(`{"run": %q, "step": 3, "refused": {"focus": "no"}}`, run))
			continue
		}
		body := fmt.Sprintf(`{"run": %q, "step": %d, "refused": {}}`, run, n)
		for range 2 { // the answer to the first was lost
			if status, answer := rt.post(`/run/ready`, body); status != http.StatusOK {
				t.Fatalf("ready %d: %d %v", n, status, answer)
			}
		}
		rt.expect(shows, `codes module=2.5`)
		for range 2 {
			if status, answer := rt.post(`/run/result`, body); status != http.StatusOK {
				t.Fatalf("result %d: %d %v", n, status, answer)
			}
		}
	}
	rt.expect(shows, `note`)
	if again := rt.next(run, 12); again[`end`] != runDone {
		t.Errorf("asked again after the end: %v", again)
	}
	if status, _ := rt.post(`/run/ready`, fmt.Sprintf(`{"run": %q, "step": 1}`, run)); status != http.StatusConflict {
		t.Errorf("ready after the end: %d", status)
	}
	counts := make(map[string]int)
	for _, event := range rt.events() {
		counts[event[`event`].(string)]++
		if event[`event`] == `begin` {
			files[event[`file_id`].(string)] = true
			if event[`on_screen`] != true {
				t.Errorf("a step without a code on screen: %v", event)
			}
		}
	}
	if counts[`join`] != 1 || counts[`ready`] != 12 || counts[`result`] != 11 || counts[`shown`] != 11 || counts[`end`] != 1 {
		t.Errorf("events: %v", counts)
	}
	if len(files) != 11 {
		t.Errorf("%d different files in 11 steps", len(files))
	}

	// A script that is broken now stops the next run, and no step is lost.
	if err := os.WriteFile(rt.script, []byte(`{`), 0o644); err != nil {
		t.Fatal(err)
	}
	if status, answer := rt.post(`/run/join`, testPhone); status != http.StatusConflict {
		t.Errorf("join with a broken script: %d %v", status, answer)
	}
	if err := os.WriteFile(rt.script, []byte(testRunScript), 0o644); err != nil {
		t.Fatal(err)
	}

	// The next run has a code too large for the page, which is left out.
	status, joined = rt.post(`/run/join`, testPhone)
	if skipped, _ := joined[`skipped`].([]any); status != http.StatusOK || joined[`steps`] != 1. || len(skipped) != 1 || !strings.HasPrefix(joined[`run`].(string), `large-`) {
		t.Fatalf("second run: %d %v", status, joined)
	}
	// Joining anew leaves it unfinished, so it is offered again.
	if _, joined = rt.post(`/run/join`, testPhone); !strings.HasPrefix(joined[`run`].(string), `large-`) {
		t.Errorf("after an unfinished run: %v", joined)
	}
	if rt.next(joined[`run`].(string), 1)[`end`] != runDone {
		t.Error("the run has not ended")
	}
	// Pictures need the frame store, so the third has no step at all.
	if status, answer := rt.post(`/run/join`, testPhone); status != http.StatusConflict || !strings.Contains(answer[`reason`].(string), `--store-frames`) {
		t.Errorf("pictures without a store: %d %v", status, answer)
	}
}

func TestRunNeedsWhatThePhoneOffers(t *testing.T) {
	rt := newRunTest(t, true, testRunLimits)
	rt.openPage(`a`, 1920, 1080)
	_, joined := rt.post(`/run/join`, strings.Replace(testPhone, `"gpu", "cpu"`, `"gpu"`, 1))
	if joined[`steps`] != 6. || len(joined[`skipped`].([]any)) != 3 {
		t.Errorf("a phone without a CPU route: %v", joined)
	}
	if status, answer := rt.post(`/run/join`, `{"settings": {}}`); status != http.StatusConflict {
		t.Errorf("a phone that offers nothing: %d %v", status, answer)
	}
	for _, body := range []string{``, `[]`, `{"settings": 1}`, `{"settings": {"route": []}}`, `null`} {
		if status, answer := rt.post(`/run/join`, body); status < 400 || status >= 500 {
			t.Errorf("join %q: %d %v", body, status, answer)
		}
	}
	for path, body := range map[string]string{
		`/run/ready`: `{"run": "x", "step": -1}`, `/run/result`: `null`, `/run/shown`: `{"codes": []}`, `/run/display`: `{}`,
	} {
		if status, answer := rt.post(path, body); status < 400 || status >= 500 {
			t.Errorf("%s %s: %d %v", path, body, status, answer)
		}
	}
	if answer := rt.next(`unknown`, 0); answer[`end`] == nil {
		t.Errorf("an unknown run goes on: %v", answer)
	}
}

// A step goes on without an optional setting that the phone does not offer or
// refuses, and the phone learns whether it is skipped.
func TestRunOptionalSettings(t *testing.T) {
	rt := newRunTest(t, false, testRunLimits)
	script := `{"seconds": 6, "sender": {"colors": 8, "module": 2, "version": 6, "fps": 10}, "runs": [
		{"name": "one", "phone": {"focus": "held", "white_balance": "held", "route": "cpu"}, "optional": ["focus", "white_balance"]}]}`
	if err := os.WriteFile(rt.script, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	rt.openPage(`a`, 1920, 1080)
	for _, tt := range []struct {
		refused string
		skipped bool
	}{
		{`{"focus": "no"}`, false},
		{`{"focus": "no", "route": "no"}`, true},
	} {
		status, joined := rt.post(`/run/join`, testPhone)
		if status != http.StatusOK || joined[`steps`] != 1. {
			t.Fatalf("join: %d %v", status, joined)
		}
		run := joined[`run`].(string)
		if phone := rt.next(run, 0)[`phone`].(map[string]any); len(phone) != 2 || phone[`focus`] != `held` || phone[`route`] != `cpu` {
			t.Errorf("the phone is asked for %v, want no white_balance, which it does not offer", phone)
		}
		for range 2 { // the answer to the first was lost
			_, answer := rt.post(`/run/ready`, fmt.Sprintf(`{"run": %q, "step": 1, "refused": %s}`, run, tt.refused))
			if skipped := answer[`skipped`] == true; skipped != tt.skipped {
				t.Errorf("refused %s: skipped %t, want %t", tt.refused, skipped, tt.skipped)
			}
		}
		if end := rt.next(run, 1)[`end`]; (end == runDone) == tt.skipped {
			t.Errorf("refused %s: the run ends with %q", tt.refused, end)
		}
	}
}

// Every step has a file of its own, megabytes with its code. A run of many steps
// keeps none that it is done with, also if the phone asks for the step again.
func TestRunLetsGoOfItsSteps(t *testing.T) {
	rt := newRunTest(t, false, testRunLimits)
	rt.openPage(`a`, 1920, 1080)
	_, joined := rt.post(`/run/join`, testPhone)
	run := joined[`run`].(string)
	for n := 1; n <= 3; n++ {
		rt.next(run, n-1)
		refused := `{}`
		if n == 2 {
			refused = `{"focus": "no"}`
		}
		body := fmt.Sprintf(`{"run": %q, "step": %d, "refused": %s}`, run, n, refused)
		rt.post(`/run/ready`, body)
		rt.post(`/run/result`, body)
		rt.runs.mu.Lock()
		if step := rt.runs.run.steps[n-1]; !step.over || step.encoded != nil || step.begun != nil {
			t.Errorf("step %d is over and keeps its file", n)
		}
		rt.runs.mu.Unlock()
	}
	if step := rt.next(run, 1); step[`step`] != 2. {
		t.Errorf("asked for step 2 again: %v", step)
	}
	if status, answer := rt.post(`/run/ready`, fmt.Sprintf(`{"run": %q, "step": 2}`, run)); status != http.StatusOK || answer[`skipped`] != true {
		t.Errorf("step 2 again: %d %v", status, answer)
	}
	if step := rt.next(run, 3); step[`step`] != 4. {
		t.Errorf("after step 3: %v", step)
	}
}

// A request that comes late, after those of later steps, is answered and changes
// nothing: steps that are over have no file left that could be shown again.
func TestRunTakesNoStepBack(t *testing.T) {
	for name, refused := range map[string]string{`measured`: `{}`, `refused`: `{"focus": "no"}`} {
		t.Run(name, func(t *testing.T) {
			rt := newRunTest(t, false, testRunLimits)
			rt.openPage(`a`, 1920, 1080)
			_, joined := rt.post(`/run/join`, testPhone)
			run := joined[`run`].(string)
			report := func(n int, refused string) {
				t.Helper()
				body := fmt.Sprintf(`{"run": %q, "step": %d, "refused": %s}`, run, n, refused)
				for _, path := range []string{`/run/ready`, `/run/result`} {
					if status, answer := rt.post(path, body); status != http.StatusOK {
						t.Errorf("%s of step %d: %d %v", path, n, status, answer)
					}
				}
			}
			// the phone passes over step 1
			rt.next(run, 1)
			report(2, `{}`)
			for range 2 {
				if step := rt.next(run, 0); step[`step`] != 1. {
					t.Errorf("asked for step 1 late: %v", step)
				}
				if status, answer := rt.post(`/run/ready`, fmt.Sprintf(`{"run": %q, "step": 1, "refused": %s}`, run, refused)); status != http.StatusConflict {
					t.Errorf("step 1 is ready late: %d %v", status, answer)
				}
				if status, answer := rt.post(`/run/result`, fmt.Sprintf(`{"run": %q, "step": 1}`, run)); status != http.StatusConflict {
					t.Errorf("the result of step 1 comes late: %d %v", status, answer)
				}
				report(2, `{}`)
			}
			rt.runs.mu.Lock()
			shown := rt.runs.show.step
			rt.runs.mu.Unlock()
			if shown != 3 {
				t.Errorf("the page shows step %d, want 3", shown)
			}
			rt.next(run, 2)
			report(3, refused)
			if step := rt.next(run, 3); step[`step`] != 4. {
				t.Errorf("after step 3: %v", step)
			}
		})
	}
}

// What a phone offers of pictures is for the whole run. A join that begins no
// run leaves none open in the log.
func TestRunCountsAllItsPictures(t *testing.T) {
	for _, tt := range []struct {
		repeat, frames int
		want           int
	}{{5, 20, http.StatusOK}, {6, 20, http.StatusConflict}, {1, 101, http.StatusConflict}} {
		rt := newRunTest(t, true, testRunLimits)
		script := fmt.Sprintf(`{"seconds": 1, "repeat": %d, "capture": {"frames": %d}, "sender": {"module": 2, "version": 6, "fps": 10}, "runs": [{"name": "one"}]}`, tt.repeat, tt.frames)
		if err := os.WriteFile(rt.script, []byte(script), 0o644); err != nil {
			t.Fatal(err)
		}
		rt.openPage(`a`, 1920, 1080)
		status, answer := rt.post(`/run/join`, testPhone)
		if status != tt.want {
			t.Errorf("%d pictures: %d %v", tt.repeat*tt.frames, status, answer)
		}
		events := rt.events()
		if last := events[len(events)-1][`event`]; status == http.StatusConflict && last != `end` {
			t.Errorf("%d pictures: the log ends with %q", tt.repeat*tt.frames, last)
		}
	}
}

// The names of what a phone refuses come from the phone and may be anything.
func TestRunLogsLines(t *testing.T) {
	rt := newRunTest(t, false, testRunLimits)
	var logs bytes.Buffer
	rt.runs.diag.logger.SetOutput(&logs)
	script := `{"seconds": 1, "sender": {"module": 2, "version": 6, "fps": 10}, "runs": [{"name": "one"}]}`
	if err := os.WriteFile(rt.script, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	rt.openPage(`a`, 1920, 1080)
	_, joined := rt.post(`/run/join`, testPhone)
	run := joined[`run`].(string)
	rt.next(run, 0)
	rt.post(`/run/ready`, fmt.Sprintf(`{"run": %q, "step": 1, "refused": {"a\nrun x end: done": "no"}}`, run))
	rt.next(run, 1)
	for line := range strings.Lines(logs.String()) {
		if strings.HasPrefix(line, `run x`) {
			t.Errorf("the phone wrote the line %q", line)
		}
	}
	if !strings.Contains(logs.String(), `refused every step`) {
		t.Errorf("log %q", logs.String())
	}
}

// A run ends when one of the two devices is gone or the runs are closed.
func TestRunEndsWithoutPhoneOrPage(t *testing.T) {
	limits := testRunLimits
	limits.silence = 300 * time.Millisecond
	rt := newRunTest(t, false, limits)
	shows := rt.openPage(`a`, 1920, 1080)
	rt.expect(shows, `note`)
	_, joined := rt.post(`/run/join`, testPhone)
	for got := range shows { // the still code may be over before the page asks
		if got == `note` {
			break
		}
	}
	if answer := rt.next(joined[`run`].(string), 0); answer[`end`] != `the phone fell silent` {
		t.Errorf("a silent phone: %v", answer)
	}

	// The page is closed in the middle of a run.
	limits = testRunLimits
	limits.displayGone = 400 * time.Millisecond
	rt = newRunTest(t, false, limits)
	rt.post(`/run/display`, `{"page": "b", "width": 1920, "height": 1080}`)
	time.Sleep(600 * time.Millisecond)
	if status, answer := rt.post(`/run/join`, testPhone); status != http.StatusConflict {
		t.Errorf("join with a page that is gone: %d %v", status, answer)
	}
	closePage := make(chan struct{})
	shows = rt.openPageUntil(`b`, 1920, 1080, closePage)
	rt.expect(shows, `note`)
	_, joined = rt.post(`/run/join`, testPhone)
	rt.expect(shows, `still module=2.5`)
	close(closePage)
	time.Sleep(600 * time.Millisecond)
	if answer := rt.next(joined[`run`].(string), 0); answer[`end`] != `the display's page is gone` {
		t.Errorf("a run without its page: %v", answer)
	}

	// The program that shows the codes closes the runs.
	rt = newRunTest(t, false, testRunLimits)
	shows = rt.openPage(`c`, 1920, 1080)
	rt.expect(shows, `note`)
	_, joined = rt.post(`/run/join`, testPhone)
	rt.expect(shows, `still module=2.5`)
	rt.runs.Close()
	rt.expect(shows, `note`)
	if answer := rt.next(joined[`run`].(string), 0); answer[`end`] != `the runs were closed on the display` {
		t.Errorf("a run whose display was closed: %v", answer)
	}
	if status, answer := rt.post(`/run/join`, testPhone); status != http.StatusConflict {
		t.Errorf("join after the runs were closed: %d %v", status, answer)
	}
}

// Only a phone that takes marked codes gets them.
func TestRunMarksItsCodes(t *testing.T) {
	rt := newRunTest(t, false, testRunLimits)
	rt.openPage(`a`, 1920, 1080)
	for _, marked := range []bool{false, true} {
		if status, answer := rt.post(`/run/join`, fmt.Sprintf(`{"marked_tests": %t, %s`, marked, strings.TrimPrefix(testPhone, `{`))); status != http.StatusOK {
			t.Fatalf("join: %d %v", status, answer)
		}
		rt.runs.mu.Lock()
		still, codes := rt.runs.show.stream, rt.runs.run.step(1).encoded
		rt.runs.mu.Unlock()
		stream, err := codes()
		if err != nil {
			t.Fatal(err)
		}
		for _, st := range []*jabstream.Stream{still, stream} {
			for code := range st.FrameBytes() {
				if got := receive.FrameTest(code); got != marked {
					t.Errorf("marked = %t, want %t", got, marked)
				}
				break
			}
		}
	}
}

// Whoever holds the phone learns from the page how many runs are left and
// what kept one from measuring.
func TestRunPageSaysWhatIsLeft(t *testing.T) {
	rt := newRunTest(t, false, testRunLimits)
	script := `{"seconds": 6, "sender": {"colors": 8, "module": 2, "version": 6, "fps": 10}, "runs": [
		{"name": "one", "vary": {"sender.fps": [5, 10]}}, {"name": "two"}]}`
	if err := os.WriteFile(rt.script, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	if status, answer := rt.post(`/run/display`, `{"page": "a", "width": 1920, "height": 1080, "awake": "missing"}`); status != http.StatusOK {
		t.Fatalf("display: %d %v", status, answer)
	}
	play := func(number, refused int, heat string) (end, note string) {
		t.Helper()
		status, joined := rt.post(`/run/join`, testPhone)
		if status != http.StatusOK {
			t.Fatalf("join: %d %v", status, joined)
		}
		if joined[`number`] != float64(number) || joined[`of`] != 2. {
			t.Errorf("the phone is told run %v of %v, want %d of 2", joined[`number`], joined[`of`], number)
		}
		if joined[`awake`] != `missing` {
			t.Errorf("the phone is told awake=%v", joined[`awake`])
		}
		run, steps := joined[`run`].(string), int(joined[`steps`].(float64))
		for n := 1; n <= steps; n++ {
			rt.next(run, n-1)
			if n <= refused {
				rt.post(`/run/ready`, fmt.Sprintf(`{"run": %q, "step": %d, "heat": %q, "refused": {"focus": "no"}}`, run, n, heat))
			}
		}
		end = rt.next(run, steps)[`end`].(string)
		resp, err := http.Get(rt.url + `/run/codes?after=0&page=a`)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		note, err = url.PathUnescape(resp.Header.Get(`Run-Note`))
		if err != nil {
			t.Fatal(err)
		}
		// only then does the page let the screen of its device turn off
		if finished, want := resp.Header.Get(`Run-Finished`) != ``, strings.Contains(note, `All parts are done`); finished != want {
			t.Errorf("finished %t with the note %q", finished, note)
		}
		return end, note
	}
	for _, tt := range []struct {
		number  int
		refused int
		heat    string
		end     string
		notes   []string
	}{
		{1, 2, `nominal`, `the phone refused every step: focus`, []string{`Next part, 1 of 2: one`}},
		{1, 1, `serious`, runDone, []string{`refused 1 of 2 steps: focus`, `phone is hot`, `Next part, 2 of 2: two`}},
		{2, 0, `nominal`, runDone, []string{`All parts are done, 2 of 2. Another start repeats them from one.`}},
		{1, 0, `nominal`, runDone, []string{`Next part, 2 of 2: two`}},
	} {
		end, note := play(tt.number, tt.refused, tt.heat)
		if end != tt.end {
			t.Errorf("the run ended with %q, want %q", end, tt.end)
		}
		for _, want := range tt.notes {
			if !strings.Contains(note, want) {
				t.Errorf("the page says %q, want %q in it", note, want)
			}
		}
		if hot := strings.Contains(note, `hot`); hot != (tt.heat == `serious`) {
			t.Errorf("heat %s: %q", tt.heat, note)
		}
	}
}

// A browser that has no fullscreen mode counts as fullscreen, so nobody is
// sent to look for one there.
func TestCodeWithoutRoom(t *testing.T) {
	for _, tt := range []struct {
		width, height int
		fullscreen    bool
		want          string
	}{
		{1000, 500, true, ``},
		{900, 400, false, `the code needs 1000x500 pixels and the page has 900x400, as it is not fullscreen`},
		{900, 400, true, `the code needs 1000x500 pixels and the page has 900x400`},
		{500, 1000, true, `the code needs 1000x500 pixels and the page has 500x1000, it may fit with the screen turned`},
	} {
		c := runCase{Needs: [2]int{1000, 500}}
		if got := c.missing(runPhone{}, runDisplay{Width: tt.width, Height: tt.height, Fullscreen: tt.fullscreen}, false); got != tt.want {
			t.Errorf("%dx%d fullscreen=%t: %q, want %q", tt.width, tt.height, tt.fullscreen, got, tt.want)
		}
	}
}
