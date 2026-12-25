package fieldtest

import (
	"fmt"
	"net/http"

	"github.com/srlehn/serve/internal/runfile"
	"github.com/srlehn/serve/internal/webui"
	"github.com/srlehn/serve/jabstream"
)

// Program is a Go program of the one-file page that a page of a run starts in a
// worker.
type Program struct {
	name   string
	script string
	wasm   []byte // gzip-compressed, or nil if the script loads it from elsewhere
}

// Programs takes the sender and the JAB Code scanner out of the page that the
// command standalone writes, so that an app that has the page needs no second
// copy of them. With the sender, the page that shows a run encodes the codes
// itself: none crosses the network, and the device that leads the run has its
// processor for reading them.
func Programs(page []byte) (encoder, scanner *Program, err error) {
	assets, err := webui.ReadPageAssets(page)
	if err != nil {
		return nil, nil, err
	}
	program := func(name, id string) *Program {
		module, ok := assets.Modules[id]
		if !ok {
			err = fmt.Errorf(`the page has no program %q in it`, id)
		}
		return &Program{name: name, wasm: module.Wasm, script: assets.Loader + `
self.serveLoadWasm = imports => WebAssembly.instantiateStreaming(fetch('` + RunPath + name + `.wasm', {cache: 'no-store'}), imports);
` + module.Worker}
	}
	encoder, scanner = program(`encoder`, `send`), program(`scanner`, `jab`)
	encoder.script += `
ready.then(() => postMessage({loaded: true}), err => postMessage({error: String(err)}));
`
	return encoder, scanner, err
}

// ServedScanner is the scanner of a serve that has its worker at an address.
func ServedScanner(worker string) *Program {
	return &Program{name: `scanner`, script: `importScripts('` + worker + `');`}
}

// register adds the addresses of the worker and its program. The program is
// large, so a page asks for the worker only where it is needed.
func (p *Program) register(mux *http.ServeMux, needed func() bool) {
	mux.HandleFunc(`GET `+RunPath+p.name+`.js`, func(w http.ResponseWriter, req *http.Request) {
		if !needed() {
			http.NotFound(w, req)
			return
		}
		w.Header().Set(`Content-Type`, `text/javascript; charset=utf-8`)
		w.Header().Set(`Cache-Control`, `no-store`)
		w.Write([]byte(p.script))
	})
	if p.wasm == nil {
		return
	}
	mux.HandleFunc(`GET `+RunPath+p.name+`.wasm`, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set(`Content-Type`, `application/wasm`)
		w.Header().Set(`Content-Encoding`, `gzip`)
		w.Header().Set(`Cache-Control`, `no-store`)
		w.Write(p.wasm)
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
