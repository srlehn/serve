package fieldtest

import (
	"fmt"
	"strings"
	"testing"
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
		return fmt.Sprintf(`{"step":%d,"capture_ms":17,"outcome":"serve","file_id":"%08x","seq":0,"name":"letter.pdf"}`, step, id)
	}
	strange := still ^ codes ^ 1
	sent := []string{record(still, 1), record(codes, 1), record(strange, 1), record(strange, 0), `{"step":1,"outcome":"finder"}`}
	stored, batch, err := rt.runs.diag.parseDecoderRecords([]byte(strings.Join(sent, "\n")))
	if err != nil || len(batch) != len(sent) {
		t.Fatalf("%d records, %v", len(batch), err)
	}
	want := append([]string(nil), sent...)
	want[2] = `{"step":1,"capture_ms":17,"outcome":"foreign"}`
	if got := strings.TrimSuffix(string(stored), "\n"); got != strings.Join(want, "\n") {
		t.Errorf("stored:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
}
