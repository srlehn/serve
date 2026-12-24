package main

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func unpackWasm(t *testing.T, encoded string) []byte {
	t.Helper()
	compressed, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	got, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestStandalone(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	parts, err := filepath.Glob(filepath.Join(root, "page", "*.*"))
	if err != nil || len(parts) == 0 {
		t.Fatalf("the parts of the page: %d, %v", len(parts), err)
	}
	paths := []string{"index.html.template", "style.css", "internal/standalone/offline.js", "internal/standalone/offline.css", "wasm/qrworker.js", "wasm/jabworker.js", "wasm/sendworker.js"}
	for _, part := range parts {
		paths = append(paths, filepath.Join("page", filepath.Base(part)))
	}
	for _, path := range paths {
		data, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	// Distinct valid minimal WASM header plus empty custom section for each fixture.
	fixtures := map[string][]byte{"qr": {0, 97, 115, 109, 1, 0, 0, 0}, "jab": {0, 97, 115, 109, 1, 0, 0, 0, 0, 1, 0}, "send": {0, 97, 115, 109, 1, 0, 0, 0, 0, 2, 1, 's'}}
	for id, data := range fixtures {
		path := "wasm/" + id + "stream.wasm"
		if id == "send" {
			path = "wasm/send.wasm"
		}
		if err := os.WriteFile(filepath.Join(dir, path), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	// The loader must survive script context escaping, even if it contains </script>.
	const loader = `// </script>`
	if err := os.WriteFile(filepath.Join(dir, "wasm/wasm_exec.js"), []byte(loader), 0644); err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(wd)
	t.Setenv("WASM_OPT", "none")
	if err := build(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("serve.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(raw)
	if strings.Count(html, "</script>") != 2 {
		t.Fatal("embedded assets broke the script element")
	}
	for _, unwanted := range []string{
		`href="/style.css"`, `id="uploadForm"`, `id="connectDialog"`,
		`class="file-list"`, `id="archiveNotices"`, `id="offlineStop"`,
		`const frameStoreURL =`, `pollArchiveStatus(`, `location.assign(cameraButton.dataset.httpsUrl)`,
	} {
		if strings.Contains(html, unwanted) {
			t.Errorf("unexpected server or obsolete UI: %q", unwanted)
		}
	}
	for _, want := range []string{
		`class="receive-files">Send a file`, `Receive a file`, `Scan JAB Code`,
		`id="localFile"`, `class="offline-send" type="button" data-transport-id="qr"`,
		`class="offline-send" type="button" data-transport-id="jab"`,
		`id="closeSenderButton"`, `class="qr-stage"`, `id="senderFullscreen"`,
		`id="developerMode"`, `id="jabOptions" hidden`, `class="camera-open"`,
		`id="optionPicker"`,
		`<link rel="icon" type="image/svg+xml" href="data:image/svg`,
		`function fitFrame()`, `return offlineWorker(backend.id);`,
		`function stopSending()`, `drawCode(`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("standalone page missing %q", want)
		}
	}
	const marker = "const offlineAssets = "
	_, after, ok := strings.Cut(html, marker)
	if !ok {
		t.Fatal("missing assets")
	}
	var got assets
	if err := json.NewDecoder(strings.NewReader(after)).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Loader != loader || len(got.Modules) != len(fixtures) {
		t.Fatal("incorrect embedded assets")
	}
	for id, want := range fixtures {
		if !bytes.Equal(unpackWasm(t, got.Modules[id].Wasm), want) || got.Modules[id].Worker == "" {
			t.Fatalf("bad module %s", id)
		}
	}
	// Missing optimizer should also work.
	t.Setenv("WASM_OPT", "serve-test-nonexistent-wasm-opt")
	if err := build(); err != nil {
		t.Fatal(err)
	}
}
