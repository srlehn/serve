// Command standalone writes the page of serve as one HTML file that works
// without a server, with its Go programs inside:
//
//	go run -tags=jabcode_non_iso_encode,jabcode_high_color github.com/srlehn/serve/standalone -o serve.html
//
// It works in every module that requires serve, so that an app can carry the
// page of the version that it is built with. The Go programs get the build
// tags of the command, which decide on the color counts of JAB Code.
package main

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/srlehn/serve/internal/gowasm"
	"github.com/srlehn/serve/internal/icon"
	"github.com/srlehn/serve/internal/webui"
	"github.com/srlehn/serve/jabstream"
)

const serveModule = `github.com/srlehn/serve`

type module struct {
	Wasm   string `json:"wasm"`
	Worker string `json:"worker"`
}
type assets struct {
	Loader  string            `json:"loader"`
	Modules map[string]module `json:"modules"`
}
type pageData struct {
	Offline       bool
	OnlyJAB       bool
	OfflineIcon   template.URL
	OfflineCSS    template.CSS
	OfflineJS     template.JS
	OfflineAssets template.JS
	Scanner       webui.ScannerBackend
	Scanners      []webui.ScannerBackend
	JABColors     []int
	JABDefaultECC map[int]int
	JABDefaultFPS map[int]float64
	HTTPSURL      string
}

func main() {
	out := flag.String("o", "serve.html", "the `file` to write")
	onlyJAB := flag.Bool("only-jab", false, "write a page that sends and receives JAB Codes only")
	flag.Parse()
	if flag.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "standalone: unexpected argument", flag.Arg(0))
		os.Exit(2)
	}
	if err := build(*out, *onlyJAB); err != nil {
		fmt.Fprintln(os.Stderr, "standalone:", err)
		os.Exit(1)
	}
}

func build(out string, onlyJAB bool) error {
	dir, err := gowasm.Output(`list`, `-m`, `-f`, `{{.Dir}}`, serveModule)
	if err != nil {
		return err
	}
	modules := []string{`send`, `jab`}
	if !onlyJAB {
		modules = append(modules, `qr`)
	}
	packed, err := pack(os.DirFS(dir), modules)
	if err != nil {
		return err
	}
	html, err := render(os.DirFS(dir), packed, onlyJAB)
	if err != nil {
		return err
	}
	// a page that is served or open must never be half a page
	f, err := os.CreateTemp(filepath.Dir(out), ".serve-html-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(html)
	if err := errors.Join(err, f.Chmod(0o644), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), out); err != nil {
		return err
	}
	fmt.Printf("built %s: %d bytes\n", out, len(html))
	return nil
}

// pack builds the Go programs and puts them beside their workers.
func pack(serve fs.FS, modules []string) (assets, error) {
	optimizer, err := findOptimizer()
	if err != nil {
		return assets{}, err
	}
	tmp, err := os.MkdirTemp("", "serve-standalone-*")
	if err != nil {
		return assets{}, err
	}
	defer os.RemoveAll(tmp)
	loader, err := gowasm.Loader()
	if err != nil {
		return assets{}, err
	}
	a := assets{Loader: string(loader), Modules: map[string]module{}}
	for _, id := range modules {
		path := filepath.Join(tmp, id+".wasm")
		if err := gowasm.Build(path, serveModule+`/wasm/`+id+`shim`, buildTags); err != nil {
			return a, err
		}
		data, err := readWasm(path, optimizer)
		if err != nil {
			return a, err
		}
		packed, err := compressWasm(data)
		if err != nil {
			return a, err
		}
		worker, err := fs.ReadFile(serve, `wasm/`+id+`worker.js`)
		if err != nil {
			return a, err
		}
		a.Modules[id] = module{Wasm: packed, Worker: string(worker)}
		fmt.Printf("%s: %d bytes WASM, %d bytes gzip/base64\n", id, len(data), len(packed))
	}
	return a, nil
}

// findOptimizer returns the path of wasm-opt, or nothing where it is not
// installed or $WASM_OPT is none.
func findOptimizer() (string, error) {
	name := cmp.Or(os.Getenv("WASM_OPT"), "wasm-opt")
	if name != "none" {
		path, err := exec.LookPath(name)
		if !errors.Is(err, exec.ErrNotFound) {
			return path, err
		}
	}
	fmt.Println("wasm-opt unavailable or disabled; skipping optimization")
	return "", nil
}

func render(serve fs.FS, packed assets, onlyJAB bool) ([]byte, error) {
	encoded, err := json.Marshal(packed) // escapes HTML-significant characters
	if err != nil {
		return nil, err
	}
	var parts [4][]byte
	for i, path := range []string{`style.css`, `standalone/offline.css`, `standalone/calibrate.js`, `standalone/offline.js`} {
		if parts[i], err = fs.ReadFile(serve, path); err != nil {
			return nil, err
		}
	}
	t, err := template.ParseFS(serve, "index.html.template", "page/*.js", "page/*.svg")
	if err != nil {
		return nil, err
	}
	data := pageData{
		Offline: true, OnlyJAB: onlyJAB,
		OfflineIcon:   template.URL("data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(icon.SVG()))),
		OfflineCSS:    template.CSS(string(parts[0]) + "\n" + string(parts[1])),
		OfflineJS:     template.JS(string(parts[2]) + "\n" + string(parts[3])),
		OfflineAssets: template.JS(encoded),
		JABColors:     jabstream.SupportedColors(),
		JABDefaultECC: jabstream.DefaultECC(), JABDefaultFPS: jabstream.DefaultFPS(),
		Scanners: []webui.ScannerBackend{webui.JABScannerBackend()},
	}
	if !onlyJAB {
		data.Scanners = slices.Insert(data.Scanners, 0, webui.QRScannerBackend())
	}
	data.Scanner = data.Scanners[0]
	var html bytes.Buffer
	err = t.Execute(&html, data)
	return html.Bytes(), err
}

func compressWasm(data []byte) (string, error) {
	var buf bytes.Buffer
	w, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return "", err
	}
	if _, err := w.Write(data); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

// readWasm reads a program after the optimizer, if there is one. That it fails
// is an error, as the page would silently get larger otherwise.
func readWasm(path, optimizer string) ([]byte, error) {
	if optimizer == "" {
		return os.ReadFile(path)
	}
	out := path + ".small"
	cmd := exec.Command(optimizer, "-Oz", "--all-features", path, "-o", out)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("wasm-opt %s: %w", path, err)
	}
	return os.ReadFile(out)
}
