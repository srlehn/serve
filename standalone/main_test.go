package main

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/srlehn/jabcode"

	"github.com/srlehn/serve/jabstream/receive"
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

func TestPages(t *testing.T) {
	// the shortest programs that differ
	programs := map[string][]byte{"qr": {0, 97, 115, 109, 1, 0, 0, 0}, "jab": {0, 97, 115, 109, 1, 0, 0, 0, 0, 1, 0}, "send": {0, 97, 115, 109, 1, 0, 0, 0, 0, 2, 1, 's'}}
	// a script must not end where its text says so
	const loader = `// </script>`
	choosing := []string{`Scan JAB Code`, `class="receive-files">Send a file`, `data-transport-id="qr"`, `data-scanner-id="qr"`}
	both := []string{
		`Receive a file`, `class="camera-open"`, `class="camera-dialog"`, `getUserMedia`, `/jabworker.js`,
		`id="localFile"`, `class="offline-send" type="button" data-transport-id="jab"`,
		`id="closeSenderButton"`, `class="qr-stage"`, `id="senderFullscreen"`,
		`id="developerMode"`, `id="jabOptions" hidden`, `id="optionPicker"`,
		`<link rel="icon" type="image/svg+xml" href="data:image/svg`,
		`function fitFrame()`, `function stopSending()`, `drawCode(`,
	}
	served := []string{
		`href="/style.css"`, `id="uploadForm"`, `id="connectDialog"`,
		`class="file-list"`, `id="archiveNotices"`, `const frameStoreURL =`,
		`pollArchiveStatus(`, `location.assign(cameraButton.dataset.httpsUrl)`,
	}
	for _, test := range []struct {
		name           string
		onlyJAB        bool
		modules        []string
		scripts        int
		want, unwanted []string
	}{
		{"whole", false, []string{"qr", "jab", "send"}, 2, append(choosing, both...), served},
		{"only JAB Code", true, []string{"jab", "send"}, 1, both, append(choosing, served...)},
	} {
		t.Run(test.name, func(t *testing.T) {
			packed := assets{Loader: loader, Modules: map[string]module{}}
			for _, id := range test.modules {
				wasm, err := compressWasm(programs[id])
				if err != nil {
					t.Fatal(err)
				}
				packed.Modules[id] = module{Wasm: wasm, Worker: "// worker"}
			}
			raw, err := render(os.DirFS(".."), packed, test.onlyJAB)
			if err != nil {
				t.Fatal(err)
			}
			html := string(raw)
			if n := strings.Count(html, "</script>"); n != test.scripts {
				t.Errorf("%d ends of scripts, want %d", n, test.scripts)
			}
			for _, want := range test.want {
				if !strings.Contains(html, want) {
					t.Errorf("the page lacks %q", want)
				}
			}
			for _, unwanted := range test.unwanted {
				if strings.Contains(html, unwanted) {
					t.Errorf("the page has %q", unwanted)
				}
			}
			_, after, ok := strings.Cut(html, "const offlineAssets = ")
			if !ok {
				t.Fatal("the page lacks its programs")
			}
			var got assets
			if err := json.NewDecoder(strings.NewReader(after)).Decode(&got); err != nil {
				t.Fatal(err)
			}
			if got.Loader != loader || len(got.Modules) != len(test.modules) {
				t.Errorf("%d programs, want %d", len(got.Modules), len(test.modules))
			}
			for _, id := range test.modules {
				if !bytes.Equal(unpackWasm(t, got.Modules[id].Wasm), programs[id]) || got.Modules[id].Worker == "" {
					t.Errorf("the page has another program for %s", id)
				}
			}
		})
	}
}

// chooseFile gives the page a file as a user does, and posts each code that
// the page then draws, larger than the canvas has it.
const chooseFile = `
const draw = drawCode;
drawCode = (...code) => {
	draw(...code);
	const copy = new OffscreenCanvas(6 * stream.width, 6 * stream.height), context = copy.getContext('2d');
	context.imageSmoothingEnabled = false;
	context.drawImage(stream, 0, 0, copy.width, copy.height);
	const state = 'awake=' + (screenLock?.released === false) + '&visible=' + (stream.style.visibility === 'visible');
	copy.convertToBlob().then(body => fetch('/code?' + state, {method: 'POST', body}));
};
fetch('/file').then(r => r.arrayBuffer()).then(data => {
	const files = new DataTransfer();
	files.items.add(new File([data], 'a file.bin'));
	localFile.files = files.files;
	localFile.dispatchEvent(new Event('change'));
});`

// The page with only JAB Code sends in a real browser: a file that is chosen
// there comes out of the codes that it draws. As it is with the test of the
// served page, SERVE_TEST_BROWSER has the command of a Chromium.
func TestSenderInBrowser(t *testing.T) {
	command := strings.Fields(os.Getenv(`SERVE_TEST_BROWSER`))
	if len(command) == 0 {
		t.Skip(`SERVE_TEST_BROWSER names no browser`)
	}
	t.Setenv("WASM_OPT", "none")
	packed, err := pack(os.DirFS(".."), []string{"send", "jab"})
	if err != nil {
		t.Fatal(err)
	}
	page, err := render(os.DirFS(".."), packed, true)
	if err != nil {
		t.Fatal(err)
	}
	page = bytes.Replace(page, []byte(`</body>`), []byte(`<script>`+chooseFile+`</script></body>`), 1)
	file := make([]byte, 20<<10)
	rand.NewChaCha8([32]byte{3}).Read(file)

	codes := make(chan image.Image, 100)
	mux := http.NewServeMux()
	mux.HandleFunc(`/{$}`, func(w http.ResponseWriter, _ *http.Request) { w.Write(page) })
	mux.HandleFunc(`/file`, func(w http.ResponseWriter, _ *http.Request) { w.Write(file) })
	mux.HandleFunc(`/code`, func(w http.ResponseWriter, req *http.Request) {
		if state := req.URL.RawQuery; state != `awake=true&visible=true` {
			t.Errorf("a code came with %s", state)
		}
		code, err := png.Decode(req.Body)
		if err != nil {
			t.Error(err)
			return
		}
		select {
		case codes <- code:
		default:
		}
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	browser := exec.Command(command[0], append(command[1:], `--headless=new`, `--user-data-dir=`+t.TempDir(), `--no-first-run`, ts.URL)...)
	var output bytes.Buffer
	browser.Stderr = &output
	browser.WaitDelay = 10 * time.Second
	if err := browser.Start(); err != nil {
		t.Fatal(err)
	}
	stop := sync.OnceFunc(func() {
		browser.Process.Signal(syscall.SIGTERM)
		browser.Wait()
	})
	defer stop()

	decoder := jabcode.NewStream()
	collector := receive.NewCollector(receive.Limits{})
	timeout := time.After(time.Minute)
	for !collector.Done() {
		select {
		case code := <-codes:
			message, err := decoder.DecodeMessage(code)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := collector.AddBytes(message.Data); err != nil {
				t.Fatal(err)
			}
		case <-timeout:
			stop()
			t.Fatalf("the page did not send the file; the browser says:\n%s", output.String())
		}
	}
	if name, data, err := collector.File(); err != nil || name != `a file.bin` || !bytes.Equal(data, file) {
		t.Errorf("received %q with %d bytes, %v", name, len(data), err)
	}
}
