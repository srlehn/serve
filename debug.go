//go:build serve_debug

package main

import (
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/spf13/pflag"
	"github.com/srlehn/serve/jabstream"
)

const maxClientLog = 16 << 10

// debugFeatures are what helps to develop serve and the receiving apps.
// They take in, store and show what a transfer does, so only a build with
// the serve_debug tag has them, and there each is off until its flag is
// set. nodebug.go stands in for them in every other build.
type debugFeatures struct {
	browserLogging bool
	frameStore     *frameStore
	diag           *decoderDiag // nil unless --decoder-diag is set
	runs           *conductor   // nil unless --run-script is set
}

// debugParts redefine the blocks that index.html.template leaves empty.
//
//go:embed page/debug
var debugParts embed.FS

//go:embed wasm/workerlog.js
var workerLog []byte

// debugFlags adds the flags of the debug features, and returns what turns
// on those that the parsed flags ask for.
func debugFlags(flags *pflag.FlagSet) func(*server) error {
	browserLogging := flags.Bool(`browser-log`, false, `log browser scanner diagnostics`)
	storeFrames := flags.String(`store-frames`, ``, "store scanned camera frames as PNGs with this filename `PREFIX`, plus a metadata log (trailing / stores into a directory)")
	decoderDiag := flags.String(`decoder-diag`, ``, `take a receiving decoder's records at `+decoderDiagPath+", log each JAB symbol sent, and steer the rate of JAB streams that set none; the logs get this filename `PREFIX` (trailing / stores into a directory)")
	runScript := flags.String(`run-script`, ``, `lead hands-free test runs of a receiver at `+runPath+" by this script `FILE` (requires --decoder-diag)")
	return func(s *server) error {
		s.browserLogging = *browserLogging
		if *storeFrames != `` {
			s.frameStore = newFrameStore(*storeFrames)
		}
		if *decoderDiag != `` {
			s.diag = newDecoderDiag(*decoderDiag, s.logger)
		}
		if *runScript == `` {
			return nil
		}
		if s.diag == nil {
			return errors.New("--run-script needs --decoder-diag for the records")
		}
		runs, err := newConductor(s, *runScript)
		if err != nil {
			return fmt.Errorf(`run script: %w`, err)
		}
		s.runs = runs
		log.Printf(`hands-free runs: open http://localhost%s%s on this display`, httpPort, runPath)
		return nil
	}
}

func debugTemplates(t *template.Template) (*template.Template, error) {
	return t.ParseFS(debugParts, `page/debug/*`)
}

func (s *server) debugRoutes(mux *http.ServeMux) {
	if s.browserLogging {
		mux.HandleFunc("/log", s.clientLog)
	}
	if s.frameStore != nil {
		mux.HandleFunc(frameStorePath, s.storeFrame)
	}
	if s.diag != nil {
		mux.HandleFunc(decoderDiagPath, s.decoderRecords)
		mux.HandleFunc(streamRatePath, s.streamRate)
	}
	if s.runs != nil {
		s.runs.register(mux)
	}
}

// debugPageData is what the page's debug parts read.
type debugPageData struct {
	BrowserLogging bool
	FrameStoreURL  string // empty unless --store-frames is set
	DecoderDiag    bool   // --decoder-diag steers streams without a rate
}

func (d *debugFeatures) debugPage() any {
	page := debugPageData{BrowserLogging: d.browserLogging, DecoderDiag: d.diag != nil}
	if d.frameStore != nil {
		page.FrameStoreURL = frameStorePath
	}
	return page
}

// worker serves a scanner's worker, which logs only if the page asks for
// it, since developer mode is switched there.
func (d *debugFeatures) worker(script []byte) http.HandlerFunc {
	plain := serveStatic(`text/javascript`, script)
	if !d.browserLogging {
		return plain
	}
	logging := serveStatic(`text/javascript`, slices.Concat(workerLog, script))
	return func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Query().Get(`log`) == `1` {
			logging(w, req)
			return
		}
		plain(w, req)
	}
}

// streamWatch shows one JAB stream to the decoder diagnostics, if they
// are on.
type streamWatch struct {
	diag *decoderDiag
	live *liveStream
}

func (d *debugFeatures) watch(id int64, path string, st *jabstream.Stream, sender *jabstream.Sender, steered bool) streamWatch {
	if d.diag == nil {
		return streamWatch{}
	}
	return streamWatch{d.diag, d.diag.open(id, path, st, sender, steered, time.Now())}
}

func (w streamWatch) sent(part uint64, parts []int, at time.Time) {
	if w.diag != nil {
		w.diag.sent(w.live, int64(part), parts, at)
	}
}

func (w streamWatch) close() {
	if w.diag != nil {
		w.diag.close(w.live, time.Now())
	}
}

func (s *server) clientLog(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if !sameOrigin(req) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxClientLog))
	if err != nil {
		status := http.StatusBadRequest
		message := `could not read browser log`
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			status = http.StatusRequestEntityTooLarge
			message = `browser log is too large`
		}
		s.requestError(w, req, status, message, err)
		return
	}
	if message := strings.TrimSpace(string(body)); message != `` {
		s.logger.Printf("browser message=%q", message)
	}
	w.WriteHeader(http.StatusNoContent)
}
