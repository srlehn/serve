package fieldtest

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// In a run the camera can see the code of anybody around. Its record must not
// tell which file that was, while those of the run's own codes stay whole.
func TestRunKeepsNothingOfStrangeCodes(t *testing.T) {
	rt := newRunTest(t, false, testRunLimits)
	rt.openPage(`a`, 1920, 1080)
	_, joined := rt.post(`/run/join`, testPhone)
	run := fmt.Sprint(joined[`run`])
	rt.next(run, 0)
	shown := func() uint32 {
		rt.runs.mu.Lock()
		defer rt.runs.mu.Unlock()
		if rt.runs.show.stream == nil {
			t.Fatalf("no code is shown: %v", joined)
		}
		return rt.runs.show.stream.FileID()
	}
	still := shown()
	if status, answer := rt.post(`/run/ready`, fmt.Sprintf(`{"run": %q, "step": 1}`, run)); status != 200 {
		t.Fatalf("ready: %d %v", status, answer)
	}
	codes := shown()
	record := func(id uint32, step int) string {
		return fmt.Sprintf(`{"capture_ms":17,"file_id":"%08x","outcome":"serve","seq":0,"step":%d}`, id, step)
	}
	strange := still ^ codes ^ 1
	sent := []string{record(still, 1), record(codes, 1), record(strange, 1), record(strange, 0), `{"outcome":"finder","step":1}`}
	stored, batch, err := rt.runs.diag.parseDecoderRecords([]byte(strings.Join(sent, "\n")))
	if err != nil || len(batch) != len(sent) {
		t.Fatalf("%d records, %v", len(batch), err)
	}
	want := append([]string(nil), sent...)
	want[2] = `{"step":1,"capture_ms":17,"outcome":"foreign"}`
	if got := strings.TrimSuffix(string(stored), "\n"); got != strings.Join(want, "\n") {
		t.Errorf("stored:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}

	// the same holds for the pictures, of whatever kind
	dir, mux := t.TempDir(), http.NewServeMux()
	NewFrameStore(dir+`/`, rt.runs.diag, log.New(io.Discard, ``, 0)).Register(mux)
	now := time.Now().UnixMilli()
	for name, test := range map[string]struct {
		query  string
		status int
	}{
		`of the run`:           {fmt.Sprintf(`step=1&t=%d&file_id=%08x`, now, codes), http.StatusNoContent},
		`strange`:              {fmt.Sprintf(`step=1&t=%d&file_id=%08x`, now, strange), http.StatusConflict},
		`strange distances`:    {fmt.Sprintf(`step=1&t=%d&file_id=%08x&kind=depth`, now, strange), http.StatusConflict},
		`not read`:             {fmt.Sprintf(`step=1&t=%d`, now), http.StatusNoContent},
		`outside of a run`:     {fmt.Sprintf(`t=%d&file_id=%08x`, now, strange), http.StatusNoContent},
		`of a run from before`: {fmt.Sprintf(`step=1&t=%d&file_id=%08x`, now-time.Hour.Milliseconds(), strange), http.StatusNoContent},
	} {
		before, _ := os.ReadDir(dir)
		size := 4
		if strings.Contains(test.query, `depth`) {
			size = 2
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, FramesPath+`?w=1&h=1&`+test.query, bytes.NewReader(make([]byte, size))))
		after, _ := os.ReadDir(dir)
		if rec.Code != test.status || (len(after) > len(before)) != (test.status == http.StatusNoContent) {
			t.Errorf("a picture %s: status %d, %d files before and %d after", name, rec.Code, len(before), len(after))
		}
	}
}
