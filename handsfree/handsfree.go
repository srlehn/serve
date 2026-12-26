// Package handsfree lets an app lead the hands-free test runs of serve: it
// shows the codes, and a phone that joins reads them.
package handsfree

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"time"

	qrcode "github.com/skip2/go-qrcode"
	"github.com/srlehn/serve/internal/fieldtest"
	"github.com/srlehn/serve/internal/webui"
)

type Options struct {
	// Script returns the script of the runs, which DEVELOPMENT.md of serve
	// describes. It is asked for again before each run.
	Script func() ([]byte, error)
	// Dir takes all files of the session, in the layout of a run of
	// "make serve". Each session needs a directory of its own.
	Dir string
	// Address returns the address at which another phone reaches the
	// Conductor, or nothing if it knows none. The page shows it as a QR
	// code, as it may itself be open at an address that only this device has.
	Address func() string
	// Page is the one-file page that the command standalone writes, or nil.
	// With it the page of a run encodes the codes itself in the steps whose
	// script says so, by the sender in it, and the browser of a phone without
	// the app can join a run, by the scanner in it.
	Page []byte
	// Load tells how busy this device is, or is nil. Whatever leads a run also
	// provides its codes, so a run that went badly may be due to it. The run's
	// log gets what Load returns at the begin and at the end of each step, so
	// counters that only grow serve best. It is called from any goroutine and
	// must return at once, with something that encoding/json can write. The
	// processor time of the app itself is logged without it.
	Load func() any
}

// Conductor serves the page that shows the codes, at /run/, and takes what
// the joining phone sends. In an app's web view the page is /run/?embedded,
// which counts as fullscreen and leaves it to the app to keep the screen on.
// A browser on another device opens /run/. With Options.Page a browser can also
// be the phone that joins: it opens /run/scan, which needs HTTPS for the camera.
// Address is then that of /run/scan, and the page /run/?embedded&browser, whose
// text is for a phone without the app.
type Conductor struct {
	mux  *http.ServeMux
	runs *fieldtest.Conductor
}

// New returns an error also for a script with a mistake in it.
func New(options Options) (*Conductor, error) {
	if options.Script == nil || options.Dir == `` || options.Address == nil {
		return nil, errors.New(`handsfree: Script, Dir and Address must be set`)
	}
	logger := log.New(sessionLog(filepath.Join(options.Dir, `log`, `serve_session_`+time.Now().Format(`2006.01.02_15:04:05`)+`.log`)), ``, log.LstdFlags)
	diag := fieldtest.NewDiag(filepath.Join(options.Dir, `diag`)+`/`, logger)
	runs, err := fieldtest.NewConductor(options.Script, diag, &webui.JABStreams{Logger: logger, Watch: diag.Watch}, true)
	if err != nil {
		return nil, err
	}
	runs.Load = options.Load
	if options.Page != nil {
		if runs.Encoder, runs.Scanner, err = fieldtest.Programs(options.Page); err != nil {
			return nil, fmt.Errorf(`handsfree: %w`, err)
		}
	}
	c := &Conductor{http.NewServeMux(), runs}
	diag.Register(c.mux)
	fieldtest.NewFrameStore(filepath.Join(options.Dir, `frames`)+`/`, logger).Register(c.mux)
	runs.Register(c.mux)
	c.mux.HandleFunc(fieldtest.LogPath, fieldtest.ClientLog(logger))
	c.mux.HandleFunc(`GET /qrurl`, func(w http.ResponseWriter, req *http.Request) {
		address := options.Address()
		if address == `` {
			http.NotFound(w, req)
			return
		}
		png, err := qrcode.Encode(address, qrcode.Medium, 256)
		if err != nil {
			webui.RequestError(logger, w, req, http.StatusInternalServerError, `could not render the address as a QR code`, err)
			return
		}
		w.Header().Set(`Content-Type`, `image/png`)
		w.Write(png)
	})
	return c, nil
}

func (c *Conductor) ServeHTTP(w http.ResponseWriter, req *http.Request) { c.mux.ServeHTTP(w, req) }

// Close ends the run under way. The phone learns so with its next request,
// and may still send the pictures it took, so the listener closes later.
func (c *Conductor) Close() { c.runs.Close() }

// sessionLog is the path of a log that begins with its first line.
type sessionLog string

func (path sessionLog) Write(line []byte) (int, error) {
	if err := fieldtest.AppendFile(string(path), line); err != nil {
		return 0, err
	}
	return len(line), nil
}
