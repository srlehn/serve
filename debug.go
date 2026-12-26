//go:build serve_debug

package main

import (
	"embed"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	"github.com/spf13/pflag"
	"github.com/srlehn/serve/internal/fieldtest"
	"github.com/srlehn/serve/usblink"
)

// debugFeatures are what helps to develop serve and the receiving apps.
// They take in, store and show what a transfer does, so only a build with
// the serve_debug tag has them, and there each is off until its flag is
// set. nodebug.go stands in for them in every other build.
type debugFeatures struct {
	browserLogging bool
	frameStore     *fieldtest.FrameStore // nil unless --store-frames is set
	diag           *fieldtest.Diag       // nil unless --decoder-diag is set
	runs           *fieldtest.Conductor  // nil unless --run-script is set
	runLists       string                // empty unless --run-lists is set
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
	decoderDiag := flags.String(`decoder-diag`, ``, `take a receiving decoder's records at `+fieldtest.RecordsPath+", log each JAB symbol sent, and steer the rate of JAB streams that set none; the logs get this filename `PREFIX` (trailing / stores into a directory)")
	runScript := flags.String(`run-script`, ``, `lead hands-free test runs of a receiver at `+fieldtest.RunPath+" by this script `FILE` (requires --decoder-diag)")
	runLists := flags.String(`run-lists`, ``, `offer the scripts in this directory at `+fieldtest.ListsPath+" to an app that leads such runs itself; `DIR`/NAME.json is the list NAME")
	return func(s *server) error {
		s.browserLogging = *browserLogging
		s.runLists = *runLists
		if *storeFrames != `` {
			s.frameStore = fieldtest.NewFrameStore(*storeFrames, s.logger)
		}
		if *decoderDiag != `` {
			s.diag = fieldtest.NewDiag(*decoderDiag, s.logger)
			s.jabStreams.Watch = s.diag.Watch
		}
		if *runScript == `` {
			return nil
		}
		if s.diag == nil {
			return errors.New("--run-script needs --decoder-diag for the records")
		}
		runs, err := fieldtest.NewConductor(func() ([]byte, error) { return os.ReadFile(*runScript) }, s.diag, &s.jabStreams, s.frameStore != nil)
		if err != nil {
			return fmt.Errorf(`run script: %w`, err)
		}
		runs.Scanner = fieldtest.ServedScanner(`/jabworker.js`)
		s.runs = runs
		log.Printf(`hands-free runs: open http://localhost%s%s on this display`, httpPort, fieldtest.RunPath)
		return nil
	}
}

func debugTemplates(t *template.Template) (*template.Template, error) {
	return t.ParseFS(debugParts, `page/debug/*`)
}

func (s *server) debugRoutes(mux *http.ServeMux) {
	if s.browserLogging {
		mux.HandleFunc(fieldtest.LogPath, fieldtest.ClientLog(s.logger))
	}
	if s.frameStore != nil {
		s.frameStore.Register(mux)
	}
	if s.diag != nil {
		s.diag.Register(mux)
	}
	if s.runs != nil {
		s.runs.Register(mux)
	}
	if s.runLists != `` {
		mux.HandleFunc(`GET `+fieldtest.ListsPath, fieldtest.Lists(s.runLists, s.logger))
	}
}

// debugServe takes the requests of an app that sends its records over the USB
// cable too, for as long as serve runs.
func (s *server) debugServe() {
	if s.diag != nil {
		go http.Serve(usblink.Listen(s.logger), s.cableHandler())
	}
}

// cableHandler has only what a run, its records and its results need. Any app
// on the phone can take the port that serve looks for, also while the computer
// is in no network, so the files stay out of its reach. The results of runs that
// an app led itself come as ZIP files: other files, or those that replace one,
// could be a script or a Makefile that someone runs later.
func (s *server) cableHandler() http.Handler {
	mux := http.NewServeMux()
	s.debugRoutes(mux)
	mux.HandleFunc(`/upload`, func(w http.ResponseWriter, req *http.Request) {
		req.URL.RawQuery = `replace=false`
		s.takeUpload(w, req, func(name string) bool { return filepath.Ext(name) == `.zip` })
	})
	return mux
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
		page.FrameStoreURL = fieldtest.FramesPath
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
