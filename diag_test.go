//go:build serve_debug

package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/srlehn/serve/jabstream"
)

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
	srv, dir := testServerWithDebug(t, log.New(io.Discard, ``, 0), `--decoder-diag`, t.TempDir()+`/`)
	if err := os.WriteFile(filepath.Join(dir, `f.bin`), streamData(), 0o644); err != nil {
		t.Fatal(err)
	}
	barcodeStreamFrames(t, srv.jab, `/jab/f.bin?fps=60`, 3)
	barcodeStreamFrames(t, srv.jab, `/jab/f.bin`, 1)
	events := readJSONLines(t, srv.diag.displayPath)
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

func TestDecoderRecordsIntake(t *testing.T) {
	srv, _ := testServerWithDebug(t, log.New(io.Discard, ``, 0), `--decoder-diag`, t.TempDir()+`/`)
	mux := srv.mux()
	post := func(body []byte, header map[string]string) int {
		req := httptest.NewRequest(http.MethodPost, decoderDiagPath, bytes.NewReader(body))
		for k, v := range header {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code
	}
	gzipped := func(s string) []byte {
		var buf bytes.Buffer
		w := gzip.NewWriter(&buf)
		io.WriteString(w, s)
		w.Close()
		return buf.Bytes()
	}

	plain := "{\"v\":1,\"frame\":7,\"file_id\":\"46b77308\",\"seq\":5,\"capture_ms\":1700000000000}\n\n  {\"v\":1,\"frame\":8,\"outcome\":\"finder\"}  \n"
	if code := post([]byte(plain), nil); code != http.StatusNoContent {
		t.Fatalf("plain batch status = %d", code)
	}
	if code := post(gzipped(`{"v":1,"frame":9}`), map[string]string{`Content-Encoding`: `gzip`}); code != http.StatusNoContent {
		t.Fatalf("gzip batch status = %d", code)
	}
	for name, tt := range map[string]struct {
		body   []byte
		header map[string]string
		code   int
	}{
		`not json`:      {[]byte("{\"v\":1}\n{\"v\":"), nil, http.StatusBadRequest},
		`not an object`: {[]byte(`[1]`), nil, http.StatusBadRequest},
		`null`:          {[]byte(`null`), nil, http.StatusBadRequest},
		`seq text`:      {[]byte(`{"seq":"5"}`), nil, http.StatusBadRequest},
		`seq range`:     {[]byte(`{"file_id":"46b77308","seq":4294967296}`), nil, http.StatusBadRequest},
		`seqs range`:    {[]byte(`{"file_id":"46b77308","seq":1,"seqs":[1,-1]}`), nil, http.StatusBadRequest},
		`file_id upper`: {[]byte(`{"file_id":"46B77308","seq":1}`), nil, http.StatusBadRequest},
		`not gzip`:      {[]byte(`{"v":1}`), map[string]string{`Content-Encoding`: `gzip`}, http.StatusBadRequest},
		`brotli`:        {[]byte(`{"v":1}`), map[string]string{`Content-Encoding`: `br`}, http.StatusUnsupportedMediaType},
		`too large`:     {bytes.Repeat([]byte(`x`), maxDiagBatch+1), nil, http.StatusRequestEntityTooLarge},
		`gzip bomb`:     {gzipped(strings.Repeat(` `, maxDiagBatch+1)), map[string]string{`Content-Encoding`: `gzip`}, http.StatusRequestEntityTooLarge},
		`cross origin`:  {[]byte(`{"v":1}`), map[string]string{`Origin`: `https://other.test`}, http.StatusForbidden},
	} {
		if code := post(tt.body, tt.header); code != tt.code {
			t.Errorf("%s: status = %d, want %d", name, code, tt.code)
		}
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, decoderDiagPath, nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET status = %d, want 405", rec.Code)
	}

	stored, err := os.ReadFile(srv.diag.decoderPath)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\"v\":1,\"frame\":7,\"file_id\":\"46b77308\",\"seq\":5,\"capture_ms\":1700000000000}\n" +
		"{\"v\":1,\"frame\":8,\"outcome\":\"finder\"}\n" +
		"{\"v\":1,\"frame\":9}\n"
	if string(stored) != want {
		t.Errorf("stored records:\n%s\nwant:\n%s", stored, want)
	}

	plainSrv, _ := testServer(t)
	rec = httptest.NewRecorder()
	plainSrv.mux().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, decoderDiagPath, strings.NewReader(`{}`)))
	if rec.Code == http.StatusNoContent {
		t.Error("records were taken without --decoder-diag")
	}
}

// The simulated receiver reads every symbol up to 8 a second and none
// above, so steering climbs from the stream's rate in steps of
// steerStep and settles on the last rate below 8.
func TestSteeringSettlesOnTheBestRate(t *testing.T) {
	var logged bytes.Buffer
	d := newDecoderDiag(t.TempDir()+`/`, log.New(&logged, ``, 0))
	st, err := jabstream.Encode(`f.bin`, []byte(`payload`), &jabstream.Options{Fountain: true, Redundancy: everyCode, FPS: 5})
	if err != nil {
		t.Fatal(err)
	}
	fileID := fmt.Sprintf(`%08x`, st.FileID())
	run := func(id int64, steered bool, levels int) *jabstream.Sender {
		sender := &jabstream.Sender{Stream: st}
		now := time.UnixMilli(1_800_000_000_000)
		ls := d.open(id, `/jab/f.bin`, st, sender, steered, now)
		defer d.close(ls, now)
		end := now.Add(time.Duration(levels) * (steerSettle + steerWindow + steerLag))
		for seq := int64(0); now.Before(end); seq++ {
			fps := sender.FPS()
			d.sent(ls, seq, []int{1}, now)
			if fps <= 8 {
				d.records([]decoderRecord{{FileID: fileID, Seq: &seq, CaptureMS: now.Add(40 * time.Millisecond).UnixMilli()}})
			} else {
				d.records([]decoderRecord{{Outcome: `finder`}, {Outcome: "two\nlines"}})
			}
			now = now.Add(time.Duration(float64(time.Second) / sender.FPS()))
		}
		return sender
	}

	steered := run(1, true, 6)
	if got := steered.FPS(); got != 7.8125 {
		t.Errorf("steered rate = %g, want 7.8125\n%s", got, logged.String())
	}
	out := logged.String()
	for _, want := range []string{
		`jab diag stream=1 fps=5 `, ` next_fps=6.25`, ` next_fps=7.8125`, ` next_fps=9.765625`,
		`offset_ms=40`, ` misses=finder:`, `,other:`,
		`jab steer stream=1 limit fps=7.8125 `,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, `jab steer stream=1 limit`); n != 1 {
		t.Errorf("logged the limit %d times, want once", n)
	}

	logged.Reset()
	fixed := run(2, false, 3)
	if got := fixed.FPS(); got != 5 {
		t.Errorf("fixed rate changed to %g", got)
	}
	if !strings.Contains(logged.String(), `jab diag stream=2 fps=5 shown=15 `) || strings.Contains(logged.String(), `next_fps`) {
		t.Errorf("fixed stream log:\n%s", logged.String())
	}
}

// A receiver that the stream's own rate is too fast for gets a slower one,
// though the search begins with a faster one.
func TestSteeringGoesBelowTheFirstRate(t *testing.T) {
	var logged bytes.Buffer
	d := newDecoderDiag(t.TempDir()+`/`, log.New(&logged, ``, 0))
	st, err := jabstream.Encode(`f.bin`, []byte(`payload`), &jabstream.Options{Fountain: true, Redundancy: everyCode, FPS: 15})
	if err != nil {
		t.Fatal(err)
	}
	fileID := fmt.Sprintf(`%08x`, st.FileID())
	sender := &jabstream.Sender{Stream: st}
	now := time.UnixMilli(1_800_000_000_000)
	ls := d.open(1, `/jab/f.bin`, st, sender, true, now)
	rates := []float64{sender.FPS()}
	end := now.Add(6 * (steerSettle + steerWindow + steerLag))
	for seq := int64(0); now.Before(end); seq++ {
		if fps := sender.FPS(); fps != rates[len(rates)-1] {
			rates = append(rates, fps)
		}
		d.sent(ls, seq, []int{1}, now)
		// reads all codes up to 13 a second, then every second one, and
		// every fourth one over 15
		every := int64(1)
		if fps := sender.FPS(); fps > 15 {
			every = 4
		} else if fps > 13 {
			every = 2
		}
		record := decoderRecord{CaptureMS: now.Add(40 * time.Millisecond).UnixMilli()}
		if seq%every == 0 {
			record.FileID, record.Seq = fileID, new(seq)
		}
		d.records([]decoderRecord{record})
		now = now.Add(time.Duration(float64(time.Second) / sender.FPS()))
	}
	if want := []float64{15, 18.75, 12, 9.6, 12}; !slices.Equal(rates, want) {
		t.Errorf("rates %v, want %v\n%s", rates, want, logged.String())
	}
	if n := strings.Count(logged.String(), `jab steer stream=1 limit fps=12 `); n != 1 {
		t.Errorf("logged the limit of 12 %d times, want once\n%s", n, logged.String())
	}
}

// A receiver that stops looking within a window says nothing about the
// rate: steering keeps it, and goes on once the receiver is back.
func TestSteeringIgnoresAReceiverThatLooksAway(t *testing.T) {
	const level = steerSettle + steerWindow + steerLag
	for name, watches := range map[string]func(inLevel time.Duration) bool{
		`stops`:  func(in time.Duration) bool { return in < steerSettle+steerWindow/3 },
		`starts`: func(in time.Duration) bool { return in >= steerSettle+steerWindow*2/3 },
		`pauses`: func(in time.Duration) bool {
			return in < steerSettle+steerWindow/3 || in >= steerSettle+steerWindow*2/3
		},
	} {
		var logged bytes.Buffer
		d := newDecoderDiag(t.TempDir()+`/`, log.New(&logged, ``, 0))
		st, err := jabstream.Encode(`f.bin`, []byte(`payload`), &jabstream.Options{Fountain: true, Redundancy: everyCode, FPS: 5})
		if err != nil {
			t.Fatal(err)
		}
		sender := &jabstream.Sender{Stream: st}
		start := time.UnixMilli(1_800_000_000_000)
		now := start
		ls := d.open(1, `/jab/f.bin`, st, sender, true, now)
		fileID := fmt.Sprintf(`%08x`, st.FileID())
		seq := int64(0)
		show := func(until time.Time, watches func(inLevel time.Duration) bool) {
			for ; now.Before(until); seq++ {
				d.sent(ls, seq, []int{1}, now)
				if watches(now.Sub(ls.levelStart)) {
					record := decoderRecord{CaptureMS: now.Add(40 * time.Millisecond).UnixMilli()}
					if sender.FPS() <= 8 {
						record.FileID, record.Seq = fileID, new(seq)
					}
					d.records([]decoderRecord{record})
				}
				now = now.Add(time.Duration(float64(time.Second) / sender.FPS()))
			}
		}
		always := func(time.Duration) bool { return true }

		show(start.Add(level+time.Second/2), always)
		if got := sender.FPS(); got != 6.25 {
			t.Fatalf("%s: rate after a watched level = %g, want 6.25", name, got)
		}
		show(start.Add(3*level), watches)
		if got := sender.FPS(); got != 6.25 || strings.Contains(logged.String(), ` limit `) {
			t.Errorf("%s: rate = %g, want 6.25 and no limit\n%s", name, got, logged.String())
		}
		show(start.Add(8*level), always)
		if got := sender.FPS(); got != 7.8125 || !strings.Contains(logged.String(), ` limit fps=7.8125 `) {
			t.Errorf("%s: rate = %g once back, want the limit 7.8125\n%s", name, got, logged.String())
		}
		if strings.Contains(logged.String(), `next_fps=0`) {
			t.Errorf("%s: logged a next rate for a level that was not judged\n%s", name, logged.String())
		}
	}
}

// A read of some symbols of a docked code counts for their parts: one
// without the primary counts too, and one of the primary alone does not
// count for the whole code.
func TestDiagnosticsCountDockedSymbols(t *testing.T) {
	st, err := jabstream.Encode(`f.bin`, []byte(`payload`), &jabstream.Options{Plan: jabstream.Plan{Area: image.Pt(86, 66)}, Fountain: true, Redundancy: everyCode})
	if err != nil {
		t.Fatal(err)
	}
	per := st.PartsPerFrame()
	primary := per / 2
	parts := []int{primary, per / 4, per - primary - per/4}
	fileID := fmt.Sprintf(`%08x`, st.FileID())
	for name, tt := range map[string]struct {
		records func(first int64) []decoderRecord
		want    int // parts counted of each code
	}{
		`whole code`: {func(first int64) []decoderRecord {
			return []decoderRecord{{FileID: fileID, Seq: &first}}
		}, per},
		`primary alone`: {func(first int64) []decoderRecord {
			return []decoderRecord{{FileID: fileID, Seq: &first, Seqs: []int64{first}}}
		}, parts[0]},
		`a secondary alone`: {func(first int64) []decoderRecord {
			second := first + int64(parts[0])
			return []decoderRecord{{FileID: fileID, Seq: &second, Seqs: []int64{second}}}
		}, parts[1]},
		`a secondary alone, without seqs`: {func(first int64) []decoderRecord {
			second := first + int64(parts[0])
			return []decoderRecord{{FileID: fileID, Seq: &second}}
		}, parts[1]},
		`two overlapping reads`: {func(first int64) []decoderRecord {
			second := first + int64(parts[0])
			return []decoderRecord{
				{FileID: fileID, Seq: &first, Seqs: []int64{first, second}},
				{FileID: fileID, Seq: &second, Seqs: []int64{second, second + int64(parts[1])}},
			}
		}, per},
	} {
		var logged bytes.Buffer
		d := newDecoderDiag(t.TempDir()+`/`, log.New(&logged, ``, 0))
		now := time.UnixMilli(1_800_000_000_000)
		ls := d.open(1, `/jab/f.bin`, st, &jabstream.Sender{Stream: st}, false, now)
		end := now.Add(steerSettle + steerWindow + steerLag)
		shown := 0
		for first := int64(0); !now.After(end); first += int64(per) {
			d.sent(ls, first, parts, now)
			if now.Before(end) && ls.inWindow(now) {
				shown++
			}
			d.records(tt.records(first))
			now = now.Add(200 * time.Millisecond)
		}
		kib := float64(shown*tt.want*8) / 1024 / steerWindow.Seconds()
		if want := fmt.Sprintf(` KiB/s=%.2f`, kib); !strings.Contains(logged.String(), want) {
			t.Errorf("%s: logged %q, want%s", name, logged.String(), want)
		}
	}
}

// The page asks for the rate of the newest stream of the path it shows,
// sending the path as the browser escaped it.
func TestStreamRateNamesTheNewestStream(t *testing.T) {
	srv, _ := testServerWithDebug(t, log.New(io.Discard, ``, 0), `--decoder-diag`, t.TempDir()+`/`)
	st, err := jabstream.Encode(`a b.bin`, []byte(`payload`), &jabstream.Options{Fountain: true, Redundancy: everyCode})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	srv.diag.open(1, `/jab/a b.bin`, st, &jabstream.Sender{Stream: st}, true, now)
	newer := &jabstream.Sender{Stream: st}
	srv.diag.open(2, `/jab/a b.bin`, st, newer, true, now)
	if err := newer.SetFPS(6.25); err != nil {
		t.Fatal(err)
	}
	mux := srv.mux()
	for query, want := range map[string]struct {
		code int
		body string
	}{
		`?path=/jab/a%2520b.bin`: {http.StatusOK, "{\"fps\":6.25}\n"},
		`?path=/jab/other.bin`:   {http.StatusNotFound, ``},
		`?path=%25zz`:            {http.StatusBadRequest, ``},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, streamRatePath+query, nil))
		if rec.Code != want.code || want.body != `` && rec.Body.String() != want.body {
			t.Errorf("%s: %d %q, want %d %q", query, rec.Code, rec.Body.String(), want.code, want.body)
		}
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, streamRatePath, nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d, want 405", rec.Code)
	}
}
