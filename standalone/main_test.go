package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"maps"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/srlehn/jabcode"

	"github.com/srlehn/serve/internal/webui"
	"github.com/srlehn/serve/jabstream/receive"
	"github.com/srlehn/serve/testrun"
	"github.com/srlehn/serve/unixarchive"
)

func unpackWasm(t *testing.T, compressed []byte) []byte {
	t.Helper()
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
			packed := webui.PageAssets{Loader: loader, Modules: map[string]webui.PageModule{}}
			for _, id := range test.modules {
				wasm, err := compressWasm(programs[id])
				if err != nil {
					t.Fatal(err)
				}
				packed.Modules[id] = webui.PageModule{Wasm: wasm, Worker: "// worker"}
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
			got, err := webui.ReadPageAssets(raw)
			if err != nil {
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

// chooseFolder gives the page a chosen folder. Only a person can choose one, so
// the files get their paths here.
const chooseFolder = `
fetch('/file').then(r => r.arrayBuffer()).then(data => {
	const file = (path, ...content) => Object.defineProperty(new File(content, path.split('/').at(-1), {lastModified: 1e12}), 'webkitRelativePath', {value: path});
	Object.defineProperty(localFolder, 'files', {value: [file('a folder/a file.bin', data), file('a folder/in it/none'), file('a folder/in it/text', 'text')]});
	localFolder.dispatchEvent(new Event('change'));
});`

// Files of one name, which come from several folders, chosen and dropped.
const (
	chooseSeveral = `
const files = new DataTransfer();
for (const [name, content] of [['same.txt', 'one'], ['same 2.txt', 'two'], ['Same.txt', 'three'], ['.none', 'four'], ['.none', '']]) files.items.add(new File([content], name));
localFile.files = files.files;
localFile.dispatchEvent(new Event('change'));`
	dropSeveral = `
const file = (name, content) => ({name, isFile: true, file: done => done(new File([content], name))});
sendDropped([file('same.txt', 'one'), file('same 2.txt', 'two'), file('Same.txt', 'three'), file('.none', 'four'), file('.none', '')]);`
)

// calibrateWithGaps calibrates with a phone that looks away during one reading,
// a different one each time, and once with settings that it never reads. It
// sends the outcome as the name of a file.
const calibrateWithGaps = `
(async () => {
	const start = {colors: 8, px: 6, ecc: 3, rate: 10};
	const arrives = ({colors, px, ecc, rate}) => 100 * (1 - Math.abs(rate - 17.5) / 20) * (1 - Math.abs(px - 6) / 5) * (ecc === 3 ? 1 : 0.85) * (colors === 8 ? 1 : 0.95);
	const find = async sees => {
		const state = {best: start};
		let setting, n = 0;
		await calibrate(state, next => { setting = next; }, async () => {
			if (n > 500) throw new Error('it does not end');
			return sees(n++, setting) ? arrives(setting) : null;
		});
		return JSON.stringify(state.best);
	};
	let outcome = 'as well';
	try {
		const want = await find(() => true);
		for (let gap = 0; gap < 40; gap++) {
			const got = await find(n => n !== gap);
			if (got !== want) outcome = 'without reading ' + gap + ' ' + got;
		}
		if (await find((_, {px}) => px >= 6) !== want) outcome = 'with unreadable settings';
	} catch (error) {
		outcome = error.message;
	}
	sendDropped([{name: outcome, isFile: true, file: done => done(new File(['text'], outcome))}]);
})();`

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

	t.Run("calibration with gaps", func(t *testing.T) {
		if name, _ := send(t, calibrateWithGaps); name != `as well` {
			t.Errorf("the page calibrates %s", name)
		}
	})
	for what, script := range map[string]string{"several chosen files": chooseSeveral, "several dropped files": dropSeveral} {
		t.Run(what, func(t *testing.T) {
			name, data := send(t, script)
			if name != `files.tar.zst` {
				t.Errorf("received %q", name)
			}
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if _, err := unixarchive.Extract(t.Context(), root, bytes.NewReader(data), unixarchive.ExtractLimits{}); err != nil {
				t.Fatal(err)
			}
			for name, want := range map[string]string{`same.txt`: `one`, `same 2.txt`: `two`, `Same 3.txt`: `three`, `.none`: `four`, `.none 2`: ``} {
				if got, err := root.ReadFile(`files/` + name); err != nil || string(got) != want {
					t.Errorf("%s has %q, %v", name, got, err)
				}
			}
		})
	}
	t.Run("chosen file", func(t *testing.T) {
		if name, data := send(t, chooseFile); name != `a file.bin` || !bytes.Equal(data, file) {
			t.Errorf("received %q with %d bytes", name, len(data))
		}
	})
	for what, script := range map[string]string{"chosen folder": chooseFolder, "dropped folder": dropFolder} {
		t.Run(what, func(t *testing.T) {
			name, data := send(t, script)
			if name != `a folder.tar.zst` {
				t.Errorf("received %q", name)
			}
			root, err := os.OpenRoot(t.TempDir())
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
			if script == chooseFolder {
				return // a browser does not tell of empty folders there
			}
			if info, err := root.Stat(`a folder/empty`); err != nil || !info.IsDir() {
				t.Errorf("the empty folder is not there, %v", err)
			}
		})
	}
}

// postDrawn posts each code of a run as the page puts it on its canvas.
const postDrawn = `<script>
for (const [{prototype}, way] of [[CanvasRenderingContext2D, 'putImageData'], [ImageBitmapRenderingContext, 'transferFromImageBitmap']]) {
	const put = prototype[way];
	prototype[way] = function(...image) {
		put.apply(this, image);
		const copy = new OffscreenCanvas(6 * this.canvas.width, 6 * this.canvas.height), context = copy.getContext('2d');
		context.imageSmoothingEnabled = false;
		context.drawImage(this.canvas, 0, 0, copy.width, copy.height);
		copy.convertToBlob().then(body => fetch('/code', {method: 'POST', body}));
	};
}
</script>`

// tellReplaced changes the size of a page that shows a code and is replaced by
// another, and posts what is visible of it then.
const tellReplaced = `<script>
addEventListener('DOMContentLoaded', () => {
	const note = document.getElementById('note'), panel = document.getElementById('panel'), canvas = document.querySelector('canvas');
	const visible = () => (panel.hidden ? '' : ' text') + (canvas.style.visibility === 'visible' ? ' code' : '');
	let before = '';
	const watch = setInterval(() => {
		if (!note.textContent.startsWith('Another page')) {
			before = visible();
			return;
		}
		clearInterval(watch);
		dispatchEvent(new Event('resize'));
		fetch('/replaced', {method: 'POST', body: 'before:' + before + ', after:' + visible()});
	}, 20);
});
</script>`

// prepareTwice has an encoder of its own begin another file while a code of the
// one before is awaited, and posts how many codes it asked for since and what it
// got.
const prepareTwice = `<script>
{
	const encoder = new Worker('/run/encoder.js');
	const prepare = digit => encoder.postMessage({type: 'prepare', backend: 'jab', seed: digit.repeat(64), size: 65536, colors: 8, ecc: 3, version: 6});
	const files = [];
	let ready = 0, asked = 0;
	const ask = () => { asked++; encoder.postMessage({type: 'frame'}); };
	encoder.onmessage = ({data}) => {
		if (data.error) files.push(data.error);
		if (data.loaded) prepare('a');
		if (data.ready && ++ready === 1) {
			encoder.postMessage({type: 'frame'});
			prepare('b');
		} else if (data.ready) {
			ask();
		}
		if (ready < 2 || !data.frame) return;
		files.push(data.frame.fileID);
		if (asked < 20) { ask(); return; }
		setTimeout(() => fetch('/twice', {method: 'POST', body: JSON.stringify({asked, files})}), files.length === 20 ? 500 : 0);
	};
}
</script>`

// The page of a test run makes the codes of two steps in a real browser,
// with the sender of the one-file page, and they are of the files that the run's
// log names.
func TestRunInBrowser(t *testing.T) {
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
	dir := t.TempDir()
	runs, err := testrun.New(testrun.Options{
		Script: func() ([]byte, error) {
			return []byte(`{"seconds": 1, "sender": {"encoder": "page", "module": 2, "area": "61x45", "fps": 10}, "runs": [{"name": "made", "vary": {"sender.colors": [4, 8]}}]}`), nil
		},
		Dir: dir, Address: func() string { return `` }, Page: page,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer runs.Close()
	codes := make(chan image.Image, 100)
	replaced := make(chan string, 1)
	twice := make(chan []byte, 100)
	mux := http.NewServeMux()
	mux.Handle(`/`, runs)
	mux.HandleFunc(`/twice`, func(_ http.ResponseWriter, req *http.Request) {
		text, _ := io.ReadAll(req.Body)
		twice <- text
	})
	// the job of each step breaks off once on its way, and the page has to ask
	// for it again
	var broken sync.Map
	mux.HandleFunc(`/run/codes`, func(w http.ResponseWriter, req *http.Request) {
		answer := httptest.NewRecorder()
		runs.ServeHTTP(answer, req)
		maps.Copy(w.Header(), answer.Header())
		var job struct{ Still bool }
		if json.Unmarshal(answer.Body.Bytes(), &job) == nil && !job.Still {
			if _, again := broken.LoadOrStore(answer.Header().Get(`Run-Show`), true); !again {
				w.Header().Set(`Content-Length`, strconv.Itoa(answer.Body.Len()))
				w.Write(answer.Body.Bytes()[:answer.Body.Len()/2])
				// a browser asks again by itself if nothing arrived
				w.(http.Flusher).Flush()
				panic(http.ErrAbortHandler)
			}
		}
		w.WriteHeader(answer.Code)
		w.Write(answer.Body.Bytes())
	})
	mux.HandleFunc(`/run/{$}`, func(w http.ResponseWriter, req *http.Request) {
		page := httptest.NewRecorder()
		runs.ServeHTTP(page, req)
		w.Write(bytes.Replace(page.Body.Bytes(), []byte(`<body>`), []byte(`<body>`+postDrawn+tellReplaced+prepareTwice), 1))
	})
	mux.HandleFunc(`/code`, func(_ http.ResponseWriter, req *http.Request) {
		if code, err := png.Decode(req.Body); err != nil {
			t.Error(err)
		} else {
			codes <- code
		}
	})
	mux.HandleFunc(`/replaced`, func(_ http.ResponseWriter, req *http.Request) {
		text, _ := io.ReadAll(req.Body)
		replaced <- string(text)
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	defer startBrowser(t, command, ts.URL+`/run/?embedded`)()

	post := func(path, body string) (int, map[string]any) {
		t.Helper()
		resp, err := http.Post(ts.URL+path, `application/json`, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var answer map[string]any
		json.NewDecoder(resp.Body).Decode(&answer)
		return resp.StatusCode, answer
	}
	var joined map[string]any
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		var status int
		if status, joined = post(`/run/join`, `{}`); status == http.StatusOK {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("join: %d %v", status, joined)
		}
	}
	run := joined[`run`].(string)
	shown := make(map[string]int) // codes by their file
	decoder := jabcode.NewStream()
	collector := receive.NewCollector(receive.Limits{})
	read := func() {
		message, err := decoder.DecodeMessage(<-codes)
		if err != nil {
			t.Fatal(err)
		}
		progress, err := collector.AddBytes(message.Data)
		if err != nil {
			t.Fatal(err)
		}
		shown[fmt.Sprintf(`%08x`, progress.FileID)]++
	}
	for step := range 2 {
		resp, err := http.Get(fmt.Sprintf(`%s/run/step?run=%s&after=%d`, ts.URL, run, step))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		time.Sleep(time.Second) // a phone changes its settings meanwhile
		if status, answer := post(`/run/ready`, fmt.Sprintf(`{"run": %q, "step": %d}`, run, step+1)); status != http.StatusOK {
			t.Fatalf("ready: %d %v", status, answer)
		}
		time.Sleep(time.Second)
		post(`/run/result`, fmt.Sprintf(`{"run": %q, "step": %d}`, run, step+1))
	}
	time.Sleep(500 * time.Millisecond)
	for len(codes) > 0 {
		read()
	}

	begun, timed := 0, 0
	for line := range bytes.Lines(readLog(t, dir, `run`)) {
		var event struct {
			Event    string
			FileID   string    `json:"file_id"`
			OnScreen bool      `json:"on_screen"`
			Encode   []float64 `json:"encode_ms"`
			Codes    [][2]float64
		}
		if err := json.Unmarshal(line, &event); err != nil {
			t.Fatal(err)
		}
		switch event.Event {
		case `begin`:
			begun++
			// a second at 10 codes a second, on a computer that may be busy
			if !event.OnScreen || shown[event.FileID] < 5 {
				t.Errorf("the page drew %d codes of the file %s, on screen %t", shown[event.FileID], event.FileID, event.OnScreen)
			}
		case `shown`:
			timed += len(event.Codes)
			if len(event.Encode) != len(event.Codes) {
				t.Errorf("%d codes with %d times", len(event.Codes), len(event.Encode))
			}
		}
	}
	// the page draws a still code before each step
	if len(shown) != 4 || begun != 2 || timed < 10 {
		t.Errorf("codes of the files %v in %d steps, %d with a time", shown, begun, timed)
	}

	select {
	case text := <-twice:
		var got struct {
			Asked int
			Files []string
		}
		if err := json.Unmarshal(text, &got); err != nil {
			t.Fatal(err)
		}
		if one := slices.Compact(slices.Clone(got.Files)); got.Asked != 20 || len(got.Files) != got.Asked || len(one) != 1 || len(one[0]) != 8 {
			t.Errorf("%d codes were asked for and %q came", got.Asked, got.Files)
		}
	case <-time.After(30 * time.Second):
		t.Error(`an encoder makes no codes of the second file`)
	}

	// the code of a run must not come back over the text of a page that another
	// one replaced
	if status, answer := post(`/run/join`, `{}`); status != http.StatusOK {
		t.Fatalf("join: %d %v", status, answer)
	}
	<-codes
	time.Sleep(200 * time.Millisecond)
	post(`/run/display`, `{"page": "another", "width": 1000, "height": 1000, "fullscreen": true}`)
	select {
	case got := <-replaced:
		if want := `before: code, after: text`; got != want {
			t.Errorf("visible is %s, want %s", got, want)
		}
	case <-time.After(30 * time.Second):
		t.Error(`the page does not tell that it was replaced`)
	}
}

// filmRun stands in for the person with the phone and for its camera, which
// films the page that shows the run. The camera passes over a zoom above 3 and
// once over the way back to that of the start, as a browser may, and is refused until the page is loaded again. The person leaves
// the page once, while an answer hangs.
const filmRun = `<script>
addEventListener('DOMContentLoaded', () => {
	const display = document.createElement('iframe');
	display.src = '/run/?embedded';
	display.style = 'position: fixed; inset: 0; width: 100%; height: 100%; z-index: -1';
	document.body.append(display);
	const film = document.createElement('canvas'), context = film.getContext('2d');
	film.width = 1280;
	film.height = 720;
	context.imageSmoothingEnabled = false;
	setInterval(() => {
		context.fillStyle = '#777';
		context.fillRect(0, 0, film.width, film.height);
		const code = display.contentDocument.querySelector('canvas');
		if (code?.style.visibility === 'visible') context.drawImage(code, 200, 100, 10 * code.width, 10 * code.height);
	}, 30);
	const opened = [];
	const refused = !sessionStorage.refused;
	sessionStorage.refused = 1;
	navigator.mediaDevices.getUserMedia = async () => {
		if (refused) throw new DOMException('not allowed', 'NotAllowedError');
		const stream = film.captureStream(), [track] = stream.getTracks();
		const settings = track.getSettings.bind(track);
		let zoom = 1, stuck = true;
		track.getCapabilities = () => ({zoom: {min: 1, max: 5, step: 0.5}});
		track.getSettings = () => ({...settings(), zoom});
		track.applyConstraints = async ({advanced: [wanted]}) => {
			if (wanted.zoom === 1 && stuck) stuck = false;
			else if (wanted.zoom <= 3) zoom = wanted.zoom;
		};
		opened.push(track);
		return stream;
	};
	const ask = fetch;
	let hangs = false;
	window.fetch = async (path, ...options) => {
		const answer = await ask(path, ...options);
		if (path === '/run/ready') hangs = true;
		return answer;
	};
	const note = document.getElementById('note'), button = document.getElementById('start');
	let left = false;
	const person = setInterval(() => {
		const text = note.textContent;
		if (!left && hangs) {
			left = true;
			Object.defineProperty(document, 'hidden', {value: true, configurable: true});
			document.dispatchEvent(new Event('visibilitychange'));
			delete document.hidden;
		} else if (!button.hidden && !/again$/.test(button.textContent) || refused && !button.hidden || text.includes('was left')) {
			button.click();
		} else if (!button.hidden) {
			clearInterval(person);
			fetch('/told', {method: 'POST', body: text + ' ' + button.textContent + ' ' + opened.map(track => track.readyState)});
		}
	}, 50);
});
</script>`

// The page for a phone without the app reads two runs in a real browser: it
// sends what the decoder read of each step, goes on after it was left, and
// turns off the camera each time.
func TestScanInBrowser(t *testing.T) {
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
	dir := t.TempDir()
	runs, err := testrun.New(testrun.Options{
		Script: func() ([]byte, error) {
			return []byte(`{"seconds": 2, "sender": {"module": 2, "area": "61x45", "fps": 5}, "runs": [
				{"name": "workers", "vary": {"phone.in_flight": [1, 2]}},
				{"name": "sizes", "sets": [{"phone.decode_side": 800}, {"phone.focus": "held"}]},
				{"name": "zoom", "repeat": 2, "order": "mirror", "sets": [{"phone.zoom": 2}, {"phone.in_flight": 1}, {"phone.zoom": 4}]}]}`), nil
		},
		Dir: dir, Address: func() string { return `` }, Page: page,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer runs.Close()
	told := make(chan string, 1)
	mux := http.NewServeMux()
	mux.Handle(`/`, runs)
	mux.HandleFunc(`/run/scan`, func(w http.ResponseWriter, req *http.Request) {
		page := httptest.NewRecorder()
		runs.ServeHTTP(page, req)
		w.Write(bytes.Replace(page.Body.Bytes(), []byte(`<body>`), []byte(`<body>`+filmRun), 1))
	})
	// the first answer that a step is on screen stops behind its headers
	var stalled atomic.Bool
	mux.HandleFunc(`/run/ready`, func(w http.ResponseWriter, req *http.Request) {
		if stalled.Swap(true) {
			runs.ServeHTTP(w, req)
			return
		}
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-req.Context().Done()
	})
	mux.HandleFunc(`/told`, func(_ http.ResponseWriter, req *http.Request) {
		text, _ := io.ReadAll(req.Body)
		told <- string(text)
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	defer startBrowser(t, command, ts.URL+`/run/scan`)()
	select {
	case got := <-told:
		if want := `The test is over. Thank you! You can close this page. Do it again ended,ended,ended,ended`; got != want {
			t.Errorf("the page says %q, want %q", got, want)
		}
	case <-time.After(2 * time.Minute):
		t.Fatal(`the page did not get to the end`)
	}

	type key struct {
		file string
		step int
	}
	read := make(map[key]int)
	for line := range bytes.Lines(readLog(t, dir, `decoder`)) {
		var record struct {
			Step    int
			Outcome string
			FileID  string  `json:"file_id"`
			Capture int64   `json:"capture_ms"`
			MS      float64 `json:"decode_ms"`
			Seqs    []int
		}
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatal(err)
		}
		if record.Step == 0 || record.Outcome == `` || record.Capture == 0 || (len(record.Seqs) > 0) != (record.FileID != ``) {
			t.Errorf("record %s", line)
		}
		if record.Outcome == `serve` {
			read[key{record.FileID, record.Step}]++
		}
	}
	var ends []string
	begun, results := 0, 0
	zooms := make(map[string]int) // steps by the zoom asked for and in use
	var asked map[int]float64
	for line := range bytes.Lines(readLog(t, dir, `run`)) {
		var event struct {
			Event, End, Browser string
			Step                int
			FileID              string `json:"file_id"`
			Phone               struct {
				Records struct{ Sent, Lost int }
				InUse   struct{ Zoom float64 } `json:"in_use"`
				Refused map[string]string
			}
			Steps []struct {
				Step  int
				Phone map[string]float64
			}
			Skipped []any
		}
		if err := json.Unmarshal(line, &event); err != nil {
			t.Fatal(err)
		}
		switch event.Event {
		case `join`:
			if event.Browser == `` || bytes.Contains(line, []byte(`Mozilla`)) {
				t.Errorf("the browser is not told in short: %s", line)
			}
			asked = make(map[int]float64)
			for _, step := range event.Steps {
				asked[step.Step] = step.Phone[`zoom`]
			}
		case `ready`:
			used := fmt.Sprint(event.Phone.InUse.Zoom)
			if event.Phone.Refused[`zoom`] != `` {
				used = `refused`
			}
			zooms[fmt.Sprintf(`%g: %s`, asked[event.Step], used)]++
		case `begin`:
			begun++
			// two seconds at 5 codes a second, on a computer that may be busy
			if n := read[key{event.FileID, event.Step}]; n < 5 {
				t.Errorf("the page read %d codes of step %d", n, event.Step)
			}
		case `result`:
			if results++; event.Phone.Records.Sent < 5 || event.Phone.Records.Lost > 0 {
				t.Errorf("the page sent %+v", event.Phone.Records)
			}
		case `end`:
			ends = append(ends, event.End)
		}
	}
	if want := []string{`a phone joined anew`, `done`, `done`, `done`}; !slices.Equal(ends, want) || begun != 6 || results != 6 {
		t.Errorf("%d steps, %d results and the ends %q, want 6, 6 and %q", begun, results, ends, want)
	}
	// a step that sets no zoom has that of the start, whatever came before, or
	// does not count
	if want := map[string]int{`0: 1`: 4, `0: refused`: 1, `2: 2`: 2, `4: refused`: 2}; !maps.Equal(zooms, want) {
		t.Errorf("steps by their zoom: %v, want %v", zooms, want)
	}
}

// readLog returns the only log of a kind in the directory of an app's session.
func readLog(t *testing.T, dir, kind string) []byte {
	t.Helper()
	logs, _ := filepath.Glob(dir + `/diag/*-` + kind + `.jsonl`)
	if len(logs) != 1 {
		t.Fatalf("%s logs: %v", kind, logs)
	}
	data, err := os.ReadFile(logs[0])
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func withScript(page []byte, script string) []byte {
	return bytes.Replace(page, []byte(`</body>`), []byte(`<script>`+script+`</script></body>`), 1)
}

// startBrowser opens address and returns what closes the browser again, and logs
// what it printed if the test failed.
func startBrowser(t *testing.T, command []string, address string) (stop func()) {
	t.Helper()
	browser := exec.Command(command[0], append(command[1:], `--headless=new`, `--user-data-dir=`+t.TempDir(), `--no-first-run`, address)...)
	var output bytes.Buffer
	browser.Stderr = &output
	browser.WaitDelay = 10 * time.Second
	if err := browser.Start(); err != nil {
		t.Fatal(err)
	}
	return func() {
		browser.Process.Signal(syscall.SIGTERM)
		browser.Wait()
		if t.Failed() {
			t.Logf("the browser says:\n%s", output.String())
		}
	}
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

	defer startBrowser(t, command, ts.URL)()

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
			t.Fatalf("file complete: %t, setting found: %v", collector.Done(), found)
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
