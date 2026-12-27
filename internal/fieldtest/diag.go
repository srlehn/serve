// Package fieldtest takes in what a receiving phone and a scanner page report
// of a transfer, and leads test runs.
package fieldtest

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"log"
	"maps"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/srlehn/serve/internal/barcodestream"
	"github.com/srlehn/serve/internal/webui"
	"github.com/srlehn/serve/jabstream"
)

const (
	RecordsPath = `/diag`
	RatePath    = `/diag/rate`
	// maxDiagBatch bounds one posted batch of decoder records, before
	// and after decompression.
	maxDiagBatch = 4 << 20

	// A stream is measured in levels, one rate each: the receiver
	// adjusts to the rate during the settle time, the symbols written
	// in the window after it are measured, and their records may
	// arrive up to the lag later, in the app's batches.
	steerSettle = time.Second
	steerWindow = 3 * time.Second
	steerLag    = 2 * time.Second
	// steerStep is the factor by which a steered rate rises or falls.
	steerStep = 1.25
	// writtenKept is how many recent codes of a stream are kept to
	// match reads to: a minute at the highest rate.
	writtenKept = webui.MaxJABFPS * 60
)

// Diag takes the decoder's records from a receiving phone in a
// debug session and stores them beside serve's own display log, a
// line for each symbol as it goes out. From the two it reports per
// stream what was shown, what was read and where unread frames
// stopped, and it steers the rate of streams that left it to serve.
type Diag struct {
	displayPath string
	decoderPath string
	runPath     string // of test runs
	logger      *log.Logger
	start       time.Time
	fileMu      sync.Mutex

	mu      sync.Mutex
	streams map[uint32][]*liveStream // by file ID
	// lastRead is the stream the receiver read last; its unread
	// frames carry no file ID and are counted there.
	lastRead *liveStream
	// ofRuns has the file IDs of all codes that test runs showed.
	ofRuns  map[uint32]bool
	leftOut map[string]bool // by keep
}

// NewDiag returns diagnostics whose files begin with prefix.
func NewDiag(prefix string, logger *log.Logger) *Diag {
	now := time.Now()
	start := now.Format(`20060102-150405`)
	return &Diag{
		displayPath: prefix + start + `-display.jsonl`,
		decoderPath: prefix + start + `-decoder.jsonl`,
		runPath:     prefix + start + `-run.jsonl`,
		logger:      logger,
		start:       now,
		streams:     make(map[uint32][]*liveStream),
		ofRuns:      make(map[uint32]bool),
		leftOut:     make(map[string]bool),
	}
}

// decoderRecord holds the keys serve reads from a decoder record; it
// stores the others of recordFields without reading them. A
// record with a file ID and a seq, the code's first part, is a read
// code, any other an unread frame.
type decoderRecord struct {
	FileID string `json:"file_id"`
	Seq    *int64 `json:"seq"`
	// Seqs names the first part of each docked symbol that read, for a
	// code that read in part or symbols of two codes. Without it all of the
	// code did, or if Seq is not the code's first part, the one symbol that
	// Seq names.
	Seqs []int64 `json:"seqs"`
	// CaptureMS is the camera frame's time in Unix milliseconds.
	CaptureMS int64 `json:"capture_ms"`
	// Outcome says where the decode of an unread frame stopped.
	Outcome string `json:"outcome"`
	// Step is set in a test run.
	Step int64 `json:"step"`
}

// strangeRecord is what remains of the record of a test run in which the
// camera saw a code that is not of the runs. That code may be of anybody around,
// and its file ID would let whoever has the file recognize it.
type strangeRecord struct {
	Step      int64  `json:"step"`
	CaptureMS int64  `json:"capture_ms,omitempty"`
	Outcome   string `json:"outcome"`
}

// strange tells whether what a phone sends from a step of a test run is of a code
// that no run has shown.
func (d *Diag) strange(step int64, fileID string) bool {
	if step == 0 || fileID == `` {
		return false
	}
	id, _ := strconv.ParseUint(fileID, 16, 32)
	d.mu.Lock()
	defer d.mu.Unlock()
	return !d.ofRuns[uint32(id)]
}

// showsInRun notes that a test run shows a file.
func (d *Diag) showsInRun(fileID uint32) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ofRuns[fileID] = true
}

// liveStream is a running /jab/ stream as the diagnostics see it.
type liveStream struct {
	id         int64
	path       string
	fileID     uint32
	frameBytes int // the parts of one frame
	sender     *jabstream.Sender
	steered    bool
	written    map[int64]writtenSymbol // recent symbols by first part
	order      []*writtenCode          // the written codes, oldest first

	// offset is the least capture time minus write time over the
	// reads: the phone's clock against serve's, plus the delay to
	// the screen.
	offset     time.Duration
	haveOffset bool

	// the current level
	levelStart time.Time
	shown      int            // codes written in the window
	reads      int            // reads received
	read       map[int64]bool // symbols written in the window and read
	readParts  int            // the parts they carry
	misses     map[string]int
	// watched marks the stretches of the window, each as long as the
	// settle time, in which the receiver captured a frame.
	watched [steerWindow / steerSettle]bool

	best    float64 // the most new codes a second of a level
	bestFPS float64
	done    bool // steering settled on its limit
}

// writtenCode is a code as it went out: each symbol's parts follow those
// of the one before, from the part first on.
type writtenCode struct {
	first int64
	parts []int
	at    time.Time
}

type writtenSymbol struct {
	code  *writtenCode
	parts int
}

// symbols yields the first part and the part count of each symbol.
func (c *writtenCode) symbols() iter.Seq2[int64, int] {
	return func(yield func(int64, int) bool) {
		first := c.first
		for _, parts := range c.parts {
			if !yield(first, parts) {
				return
			}
			first += int64(parts)
		}
	}
}

func (ls *liveStream) inWindow(t time.Time) bool {
	from := ls.levelStart.Add(steerSettle)
	return !t.Before(from) && t.Before(from.Add(steerWindow))
}

// saw notes when the receiver captured a frame, so that a rate too fast
// to read can be told from a receiver that was not looking. A frame
// without a capture time cannot tell them apart and stands for the whole
// window.
func (ls *liveStream) saw(captureMS int64) {
	if captureMS == 0 {
		for i := range ls.watched {
			ls.watched[i] = true
		}
		return
	}
	at := time.UnixMilli(captureMS).Add(-ls.offset)
	if ls.inWindow(at) {
		ls.watched[at.Sub(ls.levelStart.Add(steerSettle))/steerSettle] = true
	}
}

// Register adds the addresses that take the records and tell the rate.
func (d *Diag) Register(mux *http.ServeMux) {
	mux.HandleFunc(RecordsPath, d.decoderRecords)
	mux.HandleFunc(RatePath, d.streamRate)
}

// Watch logs a stream that begins, and steers it if it is steered. It is for
// webui.JABStreams.
func (d *Diag) Watch(id int64, path string, st *jabstream.Stream, sender *jabstream.Sender, steered bool) webui.JABWatch {
	return streamWatch{d, d.open(id, path, st, sender, steered, time.Now())}
}

type streamWatch struct {
	diag *Diag
	live *liveStream
}

func (w streamWatch) Sent(part uint64, parts []int, at time.Time) {
	w.diag.sent(w.live, int64(part), parts, at)
}

func (w streamWatch) Close() { w.diag.close(w.live, time.Now()) }

func (d *Diag) open(id int64, path string, st *jabstream.Stream, sender *jabstream.Sender, steered bool, at time.Time) *liveStream {
	ls := &liveStream{
		id:         id,
		path:       path,
		fileID:     st.FileID(),
		frameBytes: st.PartsPerFrame() * barcodestream.PartLen,
		sender:     sender,
		steered:    steered,
		written:    make(map[int64]writtenSymbol),
		levelStart: at,
		read:       make(map[int64]bool),
		misses:     make(map[string]int),
	}
	d.mu.Lock()
	d.streams[ls.fileID] = append(d.streams[ls.fileID], ls)
	d.mu.Unlock()
	used := st.Options()
	line, err := json.Marshal(struct {
		T       int64   `json:"t"`
		Event   string  `json:"event"`
		Stream  int64   `json:"stream"`
		FileID  string  `json:"file_id"`
		Bytes   int     `json:"bytes"`
		Colors  int     `json:"colors"`
		ECC     int     `json:"ecc"`
		Version int     `json:"version,omitzero"`
		Area    [2]int  `json:"area,omitzero"`
		Single  bool    `json:"single"`
		Still   bool    `json:"still"`
		Quiet   bool    `json:"quiet"`
		Module  int     `json:"module"`
		FPS     float64 `json:"fps"`
		Steered bool    `json:"steered"`
		Parts   int     `json:"parts"`
		First   uint64  `json:"first"`
	}{at.UnixMilli(), `start`, id, fmt.Sprintf(`%08x`, ls.fileID), st.MessageBytes(),
		used.Plan.Colors, used.Plan.ECC, used.Plan.Version, [2]int{used.Plan.Area.X, used.Plan.Area.Y}, used.Plan.Single, st.Still(), used.Plan.QuietZone, used.ModulePx,
		sender.FPS(), steered, st.PartsPerFrame(), sender.First})
	if err == nil {
		d.display(append(line, '\n'))
	}
	return ls
}

func (d *Diag) close(ls *liveStream, at time.Time) {
	d.mu.Lock()
	d.streams[ls.fileID] = slices.DeleteFunc(d.streams[ls.fileID], func(c *liveStream) bool { return c == ls })
	if len(d.streams[ls.fileID]) == 0 {
		delete(d.streams, ls.fileID)
	}
	if d.lastRead == ls {
		d.lastRead = nil
	}
	d.mu.Unlock()
	d.display(fmt.Appendf(nil, `{"t":%d,"event":"end","stream":%d}`+"\n", at.UnixMilli(), ls.id))
}

// sent records a code that went out, with the parts of each of its
// symbols, and at the end of a level reports it and steers.
func (d *Diag) sent(ls *liveStream, seq int64, parts []int, at time.Time) {
	d.mu.Lock()
	if len(ls.order) == writtenKept {
		for first := range ls.order[0].symbols() {
			delete(ls.written, first)
		}
		ls.order = ls.order[1:]
	}
	code := &writtenCode{seq, parts, at}
	for first, n := range code.symbols() {
		ls.written[first] = writtenSymbol{code, n}
	}
	ls.order = append(ls.order, code)
	if ls.inWindow(at) {
		ls.shown++
	}
	var report string
	var next float64
	if !at.Before(ls.levelStart.Add(steerSettle + steerWindow + steerLag)) {
		report, next = ls.endLevel(at)
	}
	d.mu.Unlock()
	d.display(fmt.Appendf(nil, `{"t":%d,"event":"symbol","stream":%d,"seq":%d}`+"\n", at.UnixMilli(), ls.id, seq))
	if next > 0 && ls.sender.SetFPS(next) == nil {
		d.display(fmt.Appendf(nil, `{"t":%d,"event":"rate","stream":%d,"fps":%g}`+"\n", at.UnixMilli(), ls.id, next))
	}
	if report != `` {
		d.logger.Print(report)
	}
}

// endLevel reports the level that ends at at and starts the next. For
// a steered stream it returns the next rate, or 0 to keep the rate:
// the rate rises while the new parts read a second rise, and settles on
// the best one once they fall. If already the first rise brings fewer, the
// receiver may be too slow for the stream's own rate, and the rate falls
// from there in the same way. Until a read arrives there is nothing to
// judge, and the rate stays. It also stays if they fall while the receiver
// was not looking for part of the window. New parts are counted in codes'
// worth, so a docked code of which some symbols read counts as a
// fraction.
func (ls *liveStream) endLevel(at time.Time) (report string, next float64) {
	fps := ls.sender.FPS()
	fresh := float64(ls.readParts*barcodestream.PartLen) / float64(ls.frameBytes)
	rate := fresh / steerWindow.Seconds()
	kib := rate * float64(ls.frameBytes) / 1024
	if ls.reads > 0 || len(ls.misses) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, `jab diag stream=%d fps=%g shown=%d reads=%d new=%.4g symbols/s=%.2f KiB/s=%.2f`,
			ls.id, fps, ls.shown, ls.reads, fresh, rate, kib)
		if len(ls.misses) > 0 {
			b.WriteString(` misses=`)
			for i, outcome := range slices.Sorted(maps.Keys(ls.misses)) {
				if i > 0 {
					b.WriteByte(',')
				}
				fmt.Fprintf(&b, `%s:%d`, outcome, ls.misses[outcome])
			}
		}
		if ls.haveOffset {
			fmt.Fprintf(&b, ` offset_ms=%d`, ls.offset.Milliseconds())
		}
		report = b.String()
	}
	if ls.steered && !ls.done && (len(ls.read) > 0 || ls.best > 0) {
		start := ls.sender.Stream.FPS()
		better := rate > ls.best
		if better {
			ls.best, ls.bestFPS = rate, fps
		}
		if better || !slices.Contains(ls.watched[:], false) {
			switch {
			case better && fps >= start:
				next = min(fps*steerStep, webui.MaxJABFPS)
			case better, fps > start && ls.bestFPS == start:
				next = max(ls.bestFPS/steerStep, webui.MinJABFPS)
			default:
				next = ls.bestFPS
			}
			ls.done = next == ls.bestFPS
		}
		if ls.done {
			limit := fmt.Sprintf(`jab steer stream=%d limit fps=%g symbols/s=%.2f KiB/s=%.2f`,
				ls.id, ls.bestFPS, ls.best, ls.best*float64(ls.frameBytes)/1024)
			report = strings.TrimPrefix(report+"\n"+limit, "\n")
		} else if report != `` && next > 0 {
			report += fmt.Sprintf(` next_fps=%g`, next)
		}
	}
	ls.levelStart = at
	ls.shown, ls.reads, ls.readParts = 0, 0, 0
	clear(ls.read)
	clear(ls.misses)
	clear(ls.watched[:])
	return report, next
}

// records matches a batch of decoder records to the codes written. A
// read belongs to the live stream of its file that wrote one of its
// symbols last.
func (d *Diag) records(batch []decoderRecord) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, r := range batch {
		if r.FileID == `` || r.Seq == nil {
			if ls := d.lastRead; ls != nil {
				ls.misses[outcomeName(r.Outcome)]++
				ls.saw(r.CaptureMS)
			}
			continue
		}
		id, _ := strconv.ParseUint(r.FileID, 16, 32)
		seqs := r.Seqs
		if len(seqs) == 0 {
			seqs = []int64{*r.Seq}
		}
		var ls *liveStream
		var code *writtenCode
		for _, c := range d.streams[uint32(id)] {
			for _, seq := range seqs {
				if w, ok := c.written[seq]; ok && (code == nil || w.code.at.After(code.at)) {
					ls, code = c, w.code
				}
			}
		}
		if ls == nil {
			continue
		}
		d.lastRead = ls
		ls.reads++
		if len(r.Seqs) == 0 && *r.Seq == code.first {
			seqs = seqs[:0]
			for first := range code.symbols() {
				seqs = append(seqs, first)
			}
		}
		// a picture of a changing display can have symbols of two codes
		for _, seq := range seqs {
			if w, ok := ls.written[seq]; ok && ls.inWindow(w.code.at) && !ls.read[seq] {
				ls.read[seq] = true
				ls.readParts += w.parts
			}
		}
		if r.CaptureMS != 0 {
			offset := time.UnixMilli(r.CaptureMS).Sub(code.at)
			if !ls.haveOffset || offset < ls.offset {
				ls.offset, ls.haveOffset = offset, true
			}
		}
		ls.saw(r.CaptureMS)
	}
}

// rate returns the rate of the newest live stream served at path. A
// sender that changes its settings opens a new stream before the old
// one closes, and the newest is the one on screen.
func (d *Diag) rate(path string) (float64, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var newest *liveStream
	for _, streams := range d.streams {
		for _, ls := range streams {
			if ls.path == path && (newest == nil || ls.id > newest.id) {
				newest = ls
			}
		}
	}
	if newest == nil {
		return 0, false
	}
	return newest.sender.FPS(), true
}

// streamRate tells the sender page the rate of the stream it shows at
// the escaped path in the query, so that the page can say what the
// steered rate of its "auto" setting is while it changes.
func (d *Diag) streamRate(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodGet {
		webui.MethodNotAllowed(w, http.MethodGet)
		return
	}
	path, err := url.PathUnescape(req.URL.Query().Get(`path`))
	if err != nil {
		webui.RequestError(d.logger, w, req, http.StatusBadRequest, `path is not a valid escaped path`, err)
		return
	}
	fps, ok := d.rate(path)
	if !ok {
		http.NotFound(w, req)
		return
	}
	w.Header().Set(`Content-Type`, `application/json`)
	w.Header().Set(`Cache-Control`, `no-store`)
	fmt.Fprintf(w, `{"fps":%g}`+"\n", fps)
}

// outcomeName keeps an outcome that is a short plain word and names
// any other "other", so that a client can neither forge log lines nor
// grow the counts without bound.
func outcomeName(outcome string) string {
	if outcome == `` {
		return `unknown`
	}
	if len(outcome) > 32 {
		return `other`
	}
	for _, c := range []byte(outcome) {
		if !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '_' || c == '-' || c == '.') {
			return `other`
		}
	}
	return outcome
}

func (d *Diag) display(line []byte) {
	if err := d.appendFile(d.displayPath, line); err != nil {
		d.logger.Printf(`decoder diagnostics: %v`, err)
	}
}

func (d *Diag) appendFile(path string, data []byte) error {
	d.fileMu.Lock()
	defer d.fileMu.Unlock()
	return AppendFile(path, data)
}

// AppendFile adds data to the end of a file.
func AppendFile(path string, data []byte) error {
	// only now, so that a session without data leaves no empty directory
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// parseDecoderRecords checks a batch line by line: every non-empty
// line must be a JSON object whose keys serve reads are well formed.
// It returns the lines to store and the records.
func (d *Diag) parseDecoderRecords(data []byte) ([]byte, []decoderRecord, error) {
	var lines []byte
	var batch []decoderRecord
	for n, line := range bytes.Split(data, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var r decoderRecord
		if line[0] != '{' {
			return nil, nil, fmt.Errorf(`record %d is not a JSON object`, n+1)
		}
		if err := json.Unmarshal(line, &r); err != nil {
			return nil, nil, fmt.Errorf(`record %d: %v`, n+1, err)
		}
		if r.FileID != `` && !validFileID(r.FileID) {
			return nil, nil, fmt.Errorf(`record %d: file_id must be 8 lowercase hex digits`, n+1)
		}
		outside := func(seq int64) bool { return seq < 0 || seq > math.MaxUint32 }
		if r.Seq != nil && outside(*r.Seq) || slices.ContainsFunc(r.Seqs, outside) {
			return nil, nil, fmt.Errorf(`record %d: seq and seqs must be 0 to %d`, n+1, uint32(math.MaxUint32))
		}
		if d.strange(r.Step, r.FileID) {
			line, _ = json.Marshal(strangeRecord{r.Step, r.CaptureMS, `foreign`})
		} else {
			line = d.keep(recordFields, `record`, line)
		}
		lines = append(append(lines, line...), '\n')
		batch = append(batch, r)
	}
	return lines, batch, nil
}

// decoderRecords takes a batch of the decoder's records from a phone
// in a debug session as JSON lines, gzip-compressed when the request
// says so. A batch with one malformed record is refused whole, so the
// stored log holds only checked records.
func (d *Diag) decoderRecords(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		webui.MethodNotAllowed(w, http.MethodPost)
		return
	}
	if !webui.SameOrigin(req) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	var body io.Reader = http.MaxBytesReader(w, req.Body, maxDiagBatch)
	switch encoding := req.Header.Get(`Content-Encoding`); encoding {
	case ``, `identity`:
	case `gzip`:
		gz, err := gzip.NewReader(body)
		if err != nil {
			webui.RequestError(d.logger, w, req, http.StatusBadRequest, `records are not gzip-compressed`, err)
			return
		}
		defer gz.Close()
		body = gz
	default:
		webui.RequestError(d.logger, w, req, http.StatusUnsupportedMediaType,
			fmt.Sprintf(`unsupported Content-Encoding %q`, encoding), nil)
		return
	}
	data, err := io.ReadAll(io.LimitReader(body, maxDiagBatch+1))
	if err != nil {
		if maxErr := (*http.MaxBytesError)(nil); errors.As(err, &maxErr) {
			webui.RequestError(d.logger, w, req, http.StatusRequestEntityTooLarge, `record batch is too large`, err)
			return
		}
		webui.RequestError(d.logger, w, req, http.StatusBadRequest, `could not read the records`, err)
		return
	}
	if len(data) > maxDiagBatch {
		webui.RequestError(d.logger, w, req, http.StatusRequestEntityTooLarge, `record batch is too large`, nil)
		return
	}
	lines, batch, err := d.parseDecoderRecords(data)
	if err != nil {
		webui.RequestError(d.logger, w, req, http.StatusBadRequest, err.Error(), err)
		return
	}
	if err := d.appendFile(d.decoderPath, lines); err != nil {
		webui.RequestError(d.logger, w, req, http.StatusInternalServerError, `could not store the records`, err)
		return
	}
	d.records(batch)
	w.WriteHeader(http.StatusNoContent)
}
