package main

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/srlehn/jabcode"

	"github.com/srlehn/serve/jabstream/receive"
	"github.com/srlehn/serve/unixarchive"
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

// postCodes posts each code that the page draws, larger than the canvas has it.
const postCodes = `
const draw = drawCode;
drawCode = (...code) => {
	draw(...code);
	const copy = new OffscreenCanvas(6 * stream.width, 6 * stream.height), context = copy.getContext('2d');
	context.imageSmoothingEnabled = false;
	context.drawImage(stream, 0, 0, copy.width, copy.height);
	const state = 'awake=' + (screenLock?.released === false) + '&visible=' + (stream.style.visibility === 'visible');
	copy.convertToBlob().then(body => fetch('/code?' + state, {method: 'POST', body}));
};
`

// chooseFile gives the page a file as a user does.
const chooseFile = `
fetch('/file').then(r => r.arrayBuffer()).then(data => {
	const files = new DataTransfer();
	files.items.add(new File([data], 'a file.bin'));
	localFile.files = files.files;
	localFile.dispatchEvent(new Event('change'));
});`

// dropFolder gives the page the entries that it gets from a dropped folder,
// which a script cannot make, in parts as from a browser.
const dropFolder = `
fetch('/file').then(r => r.arrayBuffer()).then(data => {
	const file = (name, ...content) => ({name, isFile: true, file: done => done(new File(content, name, {lastModified: 1e12}))});
	const folder = (name, ...entries) => ({name, createReader: () => ({readEntries: done => done(entries.splice(0, 1))})});
	sendDropped([folder('a folder', file('a file.bin', data), folder('empty'), folder('in it', file('none'), file('text', 'text')))]);
});`

// tellSetting has the page calibrate in a hurry. It adds the setting on screen
// to the page's questions, for the test to answer as a phone would that reads it.
const tellSetting = `
readingPause = 30;
const ask = fetch;
const setting = () => new URLSearchParams({colors: jabColorCount(), px: jabModulePx(), ecc: defaultJABECC(), rate: defaultJABRate()});
fetch = (url, options) => ask(url.startsWith('/reading?') ? url + '&' + setting() : url, options);
const waiting = setInterval(() => {
	if (!calibration?.done) return;
	clearInterval(waiting);
	ask('/calibrated?' + setting() + '&caption=' + encodeURIComponent(caption.textContent));
}, 50);
`

// The page with only JAB Code sends in a real browser: a file that is chosen
// there and a folder that is dropped come out of the codes that it draws, also
// while it tries other settings. As it is with the test of the served page,
// SERVE_TEST_BROWSER has the command of a Chromium.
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
	file := make([]byte, 20<<10)
	rand.NewChaCha8([32]byte{3}).Read(file)
	send := func(t *testing.T, script string) (string, []byte) {
		name, data, _ := sendInBrowser(t, command, withScript(page, postCodes+script), file, nil)
		return name, data
	}
	t.Run("calibration", func(t *testing.T) {
		// best at 8 colors, 6 px, ECC 3 and 17.5 codes a second
		arrives := func(colors, px, ecc, rate float64) float64 {
			kib := 100 * (1 - math.Abs(rate-17.5)/20) * (1 - math.Abs(px-6)/5)
			if ecc != 3 {
				kib *= 0.85
			}
			if colors != 8 {
				kib *= 0.95
			}
			return kib * (0.98 + 0.04*rand.Float64())
		}
		name, data, found := sendInBrowser(t, command, withScript(page, postCodes+tellSetting+chooseFile), file, arrives)
		if name != `a file.bin` || !bytes.Equal(data, file) {
			t.Errorf("received %q with %d bytes", name, len(data))
		}
		if want := `caption=a+file.bin&colors=8&ecc=3&px=6&rate=17.5`; found.Encode() != want {
			t.Errorf("the page found %s, want %s", found.Encode(), want)
		}
	})

	t.Run("chosen file", func(t *testing.T) {
		if name, data := send(t, chooseFile); name != `a file.bin` || !bytes.Equal(data, file) {
			t.Errorf("received %q with %d bytes", name, len(data))
		}
	})
	t.Run("dropped folder", func(t *testing.T) {
		name, data := send(t, dropFolder)
		if name != `a folder.tar.zst` {
			t.Errorf("received %q", name)
		}
		dir := t.TempDir()
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		if report, err := unixarchive.Extract(t.Context(), root, bytes.NewReader(data), unixarchive.ExtractLimits{}); err != nil || report.WarningCount() > 0 {
			t.Fatalf("%+v, %v", report, err)
		}
		want := map[string]string{`a folder/a file.bin`: string(file), `a folder/in it/none`: ``, `a folder/in it/text`: `text`}
		for name, content := range want {
			got, err := root.ReadFile(name)
			if err != nil || string(got) != content {
				t.Errorf("%s has %d bytes, %v", name, len(got), err)
			}
			if info, err := root.Stat(name); err != nil || !info.ModTime().Equal(time.UnixMilli(1e12)) {
				t.Errorf("%s has another time, %v", name, err)
			}
		}
		if info, err := root.Stat(`a folder/empty`); err != nil || !info.IsDir() {
			t.Errorf("the empty folder is not there, %v", err)
		}
	})
}

func withScript(page []byte, script string) []byte {
	return bytes.Replace(page, []byte(`</body>`), []byte(`<script>`+script+`</script></body>`), 1)
}

// sendInBrowser returns the file that comes out of the codes of page. With
// arrives, which tells what a phone reads of a setting in KiB/s, it answers the
// page's questions about that, and also returns the setting that the page finds.
func sendInBrowser(t *testing.T, command []string, page, file []byte, arrives func(colors, px, ecc, rate float64) float64) (string, []byte, url.Values) {
	t.Helper()
	codes := make(chan image.Image, 100)
	calibrated := make(chan url.Values, 1)
	var asked atomic.Value // the file ID in the page's last question
	mux := http.NewServeMux()
	if arrives != nil {
		mux.HandleFunc(`/reading`, func(w http.ResponseWriter, req *http.Request) {
			query := req.URL.Query()
			asked.Store(query.Get(`file_id`))
			number := func(name string) float64 {
				n, err := strconv.ParseFloat(query.Get(name), 64)
				if err != nil {
					t.Error(err)
				}
				return n
			}
			fmt.Fprintf(w, `{"seconds": 2, "frames": 30, "whole": 28, "partial": 1, "kib_per_s": %f}`, arrives(number(`colors`), number(`px`), number(`ecc`), number(`rate`)))
		})
		mux.HandleFunc(`/calibrated`, func(_ http.ResponseWriter, req *http.Request) { calibrated <- req.URL.Query() })
	}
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

	var fileID string
	decoder := jabcode.NewStream()
	collector := receive.NewCollector(receive.Limits{})
	timeout := time.After(time.Minute)
	var found url.Values
	for !collector.Done() || arrives != nil && found == nil {
		select {
		case found = <-calibrated:
		case code := <-codes:
			if collector.Done() {
				continue
			}
			message, err := decoder.DecodeMessage(code)
			if err != nil {
				t.Fatal(err)
			}
			progress, err := collector.AddBytes(message.Data)
			if err != nil {
				t.Fatal(err)
			}
			fileID = fmt.Sprintf(`%08x`, progress.FileID)
		case <-timeout:
			stop()
			t.Fatalf("file complete: %t, setting found: %v; the browser says:\n%s", collector.Done(), found, output.String())
		}
	}
	name, data, err := collector.File()
	if err != nil {
		t.Fatal(err)
	}
	if arrives != nil && asked.Load() != fileID {
		t.Errorf("the page asked for the file %v, want %s", asked.Load(), fileID)
	}
	return name, data, found
}
