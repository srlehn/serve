package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	"github.com/srlehn/serve/jabstream"
)

const (
	decoderDiagPath = `/diag`
	streamRatePath  = `/diag/rate`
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
	// steerStep is the factor by which a steered rate rises.
	steerStep = 1.25
	// writtenKept is how many recent symbols of a stream are kept to
	// match reads to: a minute at the highest rate.
	writtenKept = maxJABFPS * 60
)

// partMemory remembers where the streams of a file stopped, so that a
// new request for the same file goes on with parts its receiver has not
// seen yet instead of starting again at part 0. Parts are the same for
// every symbol plan, so a request with other colors or error
// correction goes on too, and the receiver keeps its progress.
type partMemory struct {
	mu   sync.Mutex
	next map[uint32]uint64 // by file ID
}

func (m *partMemory) first(fileID uint32) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.next[fileID]
}

func (m *partMemory) sent(fileID uint32, next uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.next == nil {
		m.next = make(map[uint32]uint64)
	}
	m.next[fileID] = next
}

// decoderDiag takes the decoder's records from a receiving phone in a
// debug session and stores them beside serve's own display log, a
// line for each symbol as it goes out. From the two it reports per
// stream what was shown, what was read and where unread frames
// stopped, and it steers the rate of streams that left it to serve.
type decoderDiag struct {
	displayPath string
	decoderPath string
	logger      *log.Logger
	fileMu      sync.Mutex

	mu      sync.Mutex
	streams map[uint32][]*liveStream // by file ID
	// lastRead is the stream the receiver read last; its unread
	// frames carry no file ID and are counted there.
	lastRead *liveStream
}

func newDecoderDiag(prefix string, logger *log.Logger) (*decoderDiag, error) {
	if dir := filepath.Dir(prefix); dir != `.` {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf(`decoder diagnostics: %w`, err)
		}
	}
	start := time.Now().Format(`20060102-150405`)
	return &decoderDiag{
		displayPath: prefix + start + `-display.jsonl`,
		decoderPath: prefix + start + `-decoder.jsonl`,
		logger:      logger,
		streams:     make(map[uint32][]*liveStream),
	}, nil
}

// decoderRecord holds the keys serve reads from a decoder record; a
// record may carry any others, which serve stores without reading. A
// record with a file ID and a seq, the symbol's first part, is a read
// symbol, any other an unread frame.
type decoderRecord struct {
	FileID string `json:"file_id"`
	Seq    *int64 `json:"seq"`
	// CaptureMS is the camera frame's time in Unix milliseconds.
	CaptureMS int64 `json:"capture_ms"`
	// Outcome says where the decode of an unread frame stopped.
	Outcome string `json:"outcome"`
}

// liveStream is a running /jab/ stream as the diagnostics see it.
type liveStream struct {
	id         int64
	path       string
	fileID     uint32
	frameBytes int // the parts of one frame
	sender     *jabstream.Sender
	steered    bool
	written    map[int64]time.Time // recent symbols by first part
	order      []int64             // the written symbols, oldest first

	// offset is the least capture time minus write time over the
	// reads: the phone's clock against serve's, plus the delay to
	// the screen.
	offset     time.Duration
	haveOffset bool

	// the current level
	levelStart time.Time
	shown      int            // symbols written in the window
	reads      int            // reads received
	read       map[int64]bool // symbols written in the window and read
	misses     map[string]int

	best    float64 // the most new symbols a second of a level
	bestFPS float64
	done    bool // steering settled on its limit
}

func (ls *liveStream) inWindow(t time.Time) bool {
	from := ls.levelStart.Add(steerSettle)
	return !t.Before(from) && t.Before(from.Add(steerWindow))
}

func (d *decoderDiag) open(id int64, path string, st *jabstream.Stream, sender *jabstream.Sender, steered bool, at time.Time) *liveStream {
	ls := &liveStream{
		id:         id,
		path:       path,
		fileID:     st.FileID(),
		frameBytes: st.PartsPerFrame() * barcodestream.PartLen,
		sender:     sender,
		steered:    steered,
		written:    make(map[int64]time.Time),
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
		Path    string  `json:"path"`
		FileID  string  `json:"file_id"`
		Colors  int     `json:"colors"`
		ECC     int     `json:"ecc"`
		Version int     `json:"version"`
		Module  int     `json:"module"`
		FPS     float64 `json:"fps"`
		Steered bool    `json:"steered"`
		Parts   int     `json:"parts"`
		First   uint64  `json:"first"`
	}{at.UnixMilli(), `start`, id, path, fmt.Sprintf(`%08x`, ls.fileID),
		used.Plan.Colors, used.Plan.ECC, used.Plan.Version, used.ModulePx,
		sender.FPS(), steered, st.PartsPerFrame(), sender.First})
	if err == nil {
		d.display(append(line, '\n'))
	}
	return ls
}

func (d *decoderDiag) close(ls *liveStream, at time.Time) {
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

// sent records a symbol that went out, and at the end of a level
// reports it and steers.
func (d *decoderDiag) sent(ls *liveStream, seq int64, at time.Time) {
	d.mu.Lock()
	if len(ls.order) == writtenKept {
		delete(ls.written, ls.order[0])
		ls.order = ls.order[1:]
	}
	ls.written[seq] = at
	ls.order = append(ls.order, seq)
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
// the rate rises while the new symbols read a second rise, and settles
// on the best one once they fall. Until a read arrives there is
// nothing to judge, and the rate stays.
func (ls *liveStream) endLevel(at time.Time) (report string, next float64) {
	fps := ls.sender.FPS()
	rate := float64(len(ls.read)) / steerWindow.Seconds()
	kib := rate * float64(ls.frameBytes) / 1024
	if ls.reads > 0 || len(ls.misses) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, `jab diag stream=%d fps=%g shown=%d reads=%d new=%d symbols/s=%.2f KiB/s=%.2f`,
			ls.id, fps, ls.shown, ls.reads, len(ls.read), rate, kib)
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
		if rate > ls.best {
			ls.best, ls.bestFPS = rate, fps
			if fps >= maxJABFPS {
				ls.done = true
			} else {
				next = min(fps*steerStep, maxJABFPS)
			}
		} else {
			ls.done = true
			next = ls.bestFPS
		}
		if ls.done {
			limit := fmt.Sprintf(`jab steer stream=%d limit fps=%g symbols/s=%.2f KiB/s=%.2f`,
				ls.id, ls.bestFPS, ls.best, ls.best*float64(ls.frameBytes)/1024)
			report = strings.TrimPrefix(report+"\n"+limit, "\n")
		} else if report != `` {
			report += fmt.Sprintf(` next_fps=%g`, next)
		}
	}
	ls.levelStart = at
	ls.shown, ls.reads = 0, 0
	clear(ls.read)
	clear(ls.misses)
	return report, next
}

// records matches a batch of decoder records to the symbols written.
// A read belongs to the live stream of its file that wrote its seq
// last.
func (d *decoderDiag) records(batch []decoderRecord) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, r := range batch {
		if r.FileID == `` || r.Seq == nil {
			if ls := d.lastRead; ls != nil {
				ls.misses[outcomeName(r.Outcome)]++
			}
			continue
		}
		id, _ := strconv.ParseUint(r.FileID, 16, 32)
		var ls *liveStream
		var written time.Time
		for _, c := range d.streams[uint32(id)] {
			if t, ok := c.written[*r.Seq]; ok && t.After(written) {
				ls, written = c, t
			}
		}
		if ls == nil {
			continue
		}
		d.lastRead = ls
		ls.reads++
		if ls.inWindow(written) {
			ls.read[*r.Seq] = true
		}
		if r.CaptureMS != 0 {
			offset := time.UnixMilli(r.CaptureMS).Sub(written)
			if !ls.haveOffset || offset < ls.offset {
				ls.offset, ls.haveOffset = offset, true
			}
		}
	}
}

// rate returns the rate of the newest live stream served at path. A
// sender that changes its settings opens a new stream before the old
// one closes, and the newest is the one on screen.
func (d *decoderDiag) rate(path string) (float64, bool) {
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
// steered rate of its "auto" setting is while it changes. Registered
// only when -decoder-diag is set.
func (s *server) streamRate(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	path, err := url.PathUnescape(req.URL.Query().Get(`path`))
	if err != nil {
		s.requestError(w, req, http.StatusBadRequest, `path is not a valid escaped path`, err)
		return
	}
	fps, ok := s.diag.rate(path)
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

func (d *decoderDiag) display(line []byte) {
	if err := d.appendFile(d.displayPath, line); err != nil {
		d.logger.Printf(`decoder diagnostics: %v`, err)
	}
}

func (d *decoderDiag) appendFile(path string, data []byte) error {
	d.fileMu.Lock()
	defer d.fileMu.Unlock()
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
func parseDecoderRecords(data []byte) ([]byte, []decoderRecord, error) {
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
		if r.Seq != nil && (*r.Seq < 0 || *r.Seq > math.MaxUint32) {
			return nil, nil, fmt.Errorf(`record %d: seq must be 0 to %d`, n+1, uint32(math.MaxUint32))
		}
		lines = append(append(lines, line...), '\n')
		batch = append(batch, r)
	}
	return lines, batch, nil
}

// decoderRecords takes a batch of the decoder's records from a phone
// in a debug session as JSON lines, gzip-compressed when the request
// says so. A batch with one malformed record is refused whole, so the
// stored log holds only checked records. Registered only when
// -decoder-diag is set.
func (s *server) decoderRecords(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if !sameOrigin(req) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	var body io.Reader = http.MaxBytesReader(w, req.Body, maxDiagBatch)
	switch encoding := req.Header.Get(`Content-Encoding`); encoding {
	case ``, `identity`:
	case `gzip`:
		gz, err := gzip.NewReader(body)
		if err != nil {
			s.requestError(w, req, http.StatusBadRequest, `records are not gzip-compressed`, err)
			return
		}
		defer gz.Close()
		body = gz
	default:
		s.requestError(w, req, http.StatusUnsupportedMediaType,
			fmt.Sprintf(`unsupported Content-Encoding %q`, encoding), nil)
		return
	}
	data, err := io.ReadAll(io.LimitReader(body, maxDiagBatch+1))
	if err != nil {
		if maxErr := (*http.MaxBytesError)(nil); errors.As(err, &maxErr) {
			s.requestError(w, req, http.StatusRequestEntityTooLarge, `record batch is too large`, err)
			return
		}
		s.requestError(w, req, http.StatusBadRequest, `could not read the records`, err)
		return
	}
	if len(data) > maxDiagBatch {
		s.requestError(w, req, http.StatusRequestEntityTooLarge, `record batch is too large`, nil)
		return
	}
	lines, batch, err := parseDecoderRecords(data)
	if err != nil {
		s.requestError(w, req, http.StatusBadRequest, err.Error(), err)
		return
	}
	if err := s.diag.appendFile(s.diag.decoderPath, lines); err != nil {
		s.requestError(w, req, http.StatusInternalServerError, `could not store the records`, err)
		return
	}
	s.diag.records(batch)
	w.WriteHeader(http.StatusNoContent)
}
