// Build the standalone WebUI using only the Go standard library, the
// shared scanner descriptors and jabstream's defaults. Run from the
// repository root.
package main

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/srlehn/serve/internal/icon"
	"github.com/srlehn/serve/internal/webui"
	"github.com/srlehn/serve/jabstream"
)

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
	if err := build(); err != nil {
		fmt.Fprintln(os.Stderr, "standalone:", err)
		os.Exit(1)
	}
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

// Optimize a temporary copy only: the server's generated WASM remains
// unchanged. Missing optimizer is fine; an installed but failing one is
// reported as a build failure rather than silently hiding it.
func readWasm(path, optimizer, tmp string) ([]byte, error) {
	if optimizer == "" {
		return os.ReadFile(path)
	}
	out := filepath.Join(tmp, filepath.Base(path))
	cmd := exec.Command(optimizer, "-Oz", "--all-features", path, "-o", out)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("wasm-opt %s: %w", path, err)
	}
	return os.ReadFile(out)
}

func build() error {
	optimizer := os.Getenv("WASM_OPT")
	if optimizer == "" {
		optimizer = "wasm-opt"
	}
	if optimizer == "none" {
		optimizer = ""
	} else {
		path, err := exec.LookPath(optimizer)
		if err != nil && !errors.Is(err, exec.ErrNotFound) {
			return err
		}
		if err != nil {
			optimizer = ""
		} else {
			optimizer = path
		}
	}
	if optimizer == "" {
		fmt.Println("wasm-opt unavailable or disabled; skipping optimization")
	}
	tmp, err := os.MkdirTemp("", "serve-standalone-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	loader, err := os.ReadFile("wasm/wasm_exec.js")
	if err != nil {
		return err
	}
	a := assets{Loader: string(loader), Modules: map[string]module{}}
	for _, id := range []string{"qr", "jab", "send"} {
		name := id + "stream.wasm"
		if id == "send" {
			name = "send.wasm"
		}
		data, err := readWasm(filepath.Join("wasm", name), optimizer, tmp)
		if err != nil {
			return err
		}
		packed, err := compressWasm(data)
		if err != nil {
			return err
		}
		worker, err := os.ReadFile(filepath.Join("wasm", id+"worker.js"))
		if err != nil {
			return err
		}
		a.Modules[id] = module{Wasm: packed, Worker: string(worker)}
		fmt.Printf("%s: %d bytes WASM, %d bytes gzip/base64\n", id, len(data), len(packed))
	}
	encoded, err := json.Marshal(a) // escapes HTML-significant characters
	if err != nil {
		return err
	}
	css, err := os.ReadFile("style.css")
	if err != nil {
		return err
	}
	extra, err := os.ReadFile("internal/standalone/offline.css")
	if err != nil {
		return err
	}
	script, err := os.ReadFile("internal/standalone/offline.js")
	if err != nil {
		return err
	}
	t, err := template.ParseFS(os.DirFS("."), "index.html.template", "page/*.js", "page/*.svg")
	if err != nil {
		return err
	}
	scanners := []webui.ScannerBackend{webui.QRScannerBackend(), webui.JABScannerBackend()}
	data := pageData{Offline: true, OfflineIcon: template.URL("data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(icon.SVG()))), OfflineCSS: template.CSS(string(css) + "\n" + string(extra)), OfflineJS: template.JS(script), OfflineAssets: template.JS(encoded), Scanner: scanners[0], Scanners: scanners, JABColors: jabstream.SupportedColors(), JABDefaultECC: jabstream.DefaultECC(), JABDefaultFPS: jabstream.DefaultFPS()}
	// Render completely before replacing the output. A failed build never
	// leaves a partially written HTML file.
	var html bytes.Buffer
	if err := t.Execute(&html, data); err != nil {
		return err
	}
	f, err := os.CreateTemp(".", ".serve-html-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := f.Write(html.Bytes()); err != nil {
		return err
	}
	if err := f.Chmod(0644); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), "serve.html"); err != nil {
		return err
	}
	fmt.Printf("built serve.html: %d bytes\n", html.Len())
	return nil
}
