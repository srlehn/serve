package fieldtest

import (
	"errors"
	"net/http"

	"github.com/srlehn/serve/internal/runfile"
	"github.com/srlehn/serve/internal/webui"
	"github.com/srlehn/serve/jabstream"
)

// Encoder is the sender of the one-file page, for a run whose codes the page
// encodes itself. Then no code crosses the network, and the device that leads
// the run has its processor for reading them.
type Encoder struct {
	script string
	wasm   []byte // gzip-compressed
}

// NewEncoder takes the sender out of the page that the command standalone
// writes.
func NewEncoder(page []byte) (*Encoder, error) {
	assets, err := webui.ReadPageAssets(page)
	if err != nil {
		return nil, err
	}
	sender, ok := assets.Modules[`send`]
	if !ok {
		return nil, errors.New(`the page has no sender in it`)
	}
	return &Encoder{
		script: assets.Loader + `
self.serveLoadWasm = imports => WebAssembly.instantiateStreaming(fetch('/run/encoder.wasm', {cache: 'no-store'}), imports);
` + sender.Worker + `
ready.then(() => postMessage({loaded: true}), err => postMessage({error: String(err)}));
`,
		wasm: sender.Wasm,
	}, nil
}

// register adds the addresses of the page's worker. A page loads it only for
// a script that needs it, as it is large.
func (e *Encoder) register(mux *http.ServeMux, needed func() bool) {
	mux.HandleFunc(`GET /run/encoder.js`, func(w http.ResponseWriter, req *http.Request) {
		if !needed() {
			http.NotFound(w, req)
			return
		}
		w.Header().Set(`Content-Type`, `text/javascript; charset=utf-8`)
		w.Header().Set(`Cache-Control`, `no-store`)
		w.Write([]byte(e.script))
	})
	mux.HandleFunc(`GET /run/encoder.wasm`, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set(`Content-Type`, `application/wasm`)
		w.Header().Set(`Content-Encoding`, `gzip`)
		w.Header().Set(`Cache-Control`, `no-store`)
		w.Write(e.wasm)
	})
}

// pageJob is what the page needs to make the codes of a show. The names are
// those that the worker's sender reads.
type pageJob struct {
	Seed      string  `json:"seed"`
	Size      int     `json:"size"`
	FileID    string  `json:"file_id,omitempty"` // which the page's file has too
	Test      bool    `json:"test"`
	Colors    int     `json:"colors"`
	ECC       int     `json:"ecc"`
	Version   int     `json:"version,omitzero"`
	Area      *[2]int `json:"area,omitempty"`
	Single    bool    `json:"single"`
	QuietZone bool    `json:"quietZone"`
	FPS       float64 `json:"fps"`
	Still     bool    `json:"still"`
	// Then is the job after a still code, for the page to begin meanwhile.
	Then *pageJob `json:"then,omitempty"`
}

func newPageJob(st *jabstream.Stream, seed runfile.Seed, size int) *pageJob {
	used := st.Options()
	job := &pageJob{
		Seed: seed.String(), Size: size, Test: used.Test,
		Colors: used.Plan.Colors, ECC: used.Plan.ECC, Version: used.Plan.Version,
		Single: used.Plan.Single, QuietZone: used.Plan.QuietZone, FPS: used.FPS,
	}
	if area := used.Plan.Area; area.X > 0 {
		job.Area = &[2]int{area.X, area.Y}
	}
	return job
}
