package fieldtest

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testFrameStore(prefix string) *http.ServeMux {
	mux := http.NewServeMux()
	NewFrameStore(prefix, nil, log.New(io.Discard, ``, 0)).Register(mux)
	return mux
}

func TestStoreFrameRoundTrip(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), `field-`)
	handler := testFrameStore(prefix)

	// arbitrary alpha proves the store is lossless beyond the
	// opaque frames a real camera produces
	img := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	for i := range img.Pix {
		img.Pix[i] = uint8(i * 7)
	}
	target := FramesPath + `?w=3&h=2&vw=6&vh=4&zoom=2.00&crop=1.33&backend=jab&t=1721&seq=5&dropped=2&file_id=46b77308`
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, target, bytes.NewReader(img.Pix)))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("store status = %d, body %q", rec.Code, rec.Body.String())
	}

	pngs, err := filepath.Glob(prefix + `*.png`)
	if err != nil || len(pngs) != 1 {
		t.Fatalf("stored PNGs = %v, %v; want exactly one", pngs, err)
	}
	f, err := os.Open(pngs[0])
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	decoded, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if !decoded.Bounds().Eq(img.Bounds()) {
		t.Fatalf("stored frame bounds = %v, want %v", decoded.Bounds(), img.Bounds())
	}
	for y := 0; y < 2; y++ {
		for x := 0; x < 3; x++ {
			got := color.NRGBAModel.Convert(decoded.At(x, y)).(color.NRGBA)
			if want := img.NRGBAAt(x, y); got != want {
				t.Fatalf("stored pixel (%d,%d) = %v, want %v", x, y, got, want)
			}
		}
	}

	metaBytes, err := os.ReadFile(prefix + `frames.jsonl`)
	if err != nil {
		t.Fatal(err)
	}
	var meta frameMeta
	if err := json.Unmarshal(bytes.TrimSpace(metaBytes), &meta); err != nil {
		t.Fatalf("metadata line %q: %v", metaBytes, err)
	}
	if meta.File != filepath.Base(pngs[0]) || meta.Width != 3 || meta.Height != 2 ||
		meta.VideoWidth != 6 || meta.VideoHeight != 4 || meta.Backend != `jab` || meta.PageTimeMS != 1721 {
		t.Fatalf("metadata = %+v", meta)
	}
	if meta.Zoom != 2 || meta.CropZoom != 1.33 {
		t.Fatalf("metadata zoom = %v crop = %v, want 2 and 1.33", meta.Zoom, meta.CropZoom)
	}
	if meta.Seq != 5 || meta.Dropped != 2 {
		t.Fatalf("metadata seq = %d dropped = %d, want 5 and 2", meta.Seq, meta.Dropped)
	}
	// 192.0.2.1 is where httptest says that a request is from
	if bytes.Contains(metaBytes, []byte(`192.0.2.1`)) || meta.Browser != `other, other` || meta.USB {
		t.Errorf("metadata tells of the phone: %s", metaBytes)
	}
	if meta.FileID != `46b77308` {
		t.Fatalf("metadata file_id = %q, want 46b77308", meta.FileID)
	}
}

// The distances are read with other tools, so the file has to have the values
// themselves.
func TestStoreDepth(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), `field-`)
	handler := testFrameStore(prefix)
	want := []uint16{0, 812, 3000, 65535}
	var body []byte
	for _, millimeters := range want {
		body = binary.LittleEndian.AppendUint16(body, millimeters)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, FramesPath+`?kind=depth&w=2&h=2&seq=5&step=3&frame=17`, bytes.NewReader(body)))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("store status = %d, body %q", rec.Code, rec.Body.String())
	}
	line, err := os.ReadFile(prefix + `frames.jsonl`)
	if err != nil {
		t.Fatal(err)
	}
	var meta frameMeta
	if err := json.Unmarshal(line, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Kind != `depth` || !strings.HasSuffix(meta.File, `-depth.png`) || meta.Seq != 5 || meta.Step != 3 || meta.Frame != 17 {
		t.Errorf("metadata = %+v", meta)
	}
	f, err := os.Open(filepath.Join(filepath.Dir(prefix), meta.File))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	stored, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	for i, millimeters := range want {
		if got := stored.At(i%2, i/2); got != (color.Gray16{Y: millimeters}) {
			t.Errorf("value %d = %v, want %d", i, got, millimeters)
		}
	}
}

func TestStoreFrameWithoutFileID(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), `field-`)
	handler := testFrameStore(prefix)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, FramesPath+`?w=1&h=1`, bytes.NewReader(make([]byte, 4))))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("store status = %d, body %q", rec.Code, rec.Body.String())
	}
	metaBytes, err := os.ReadFile(prefix + `frames.jsonl`)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(metaBytes, []byte(`file_id`)) {
		t.Fatalf("metadata without a file_id parameter carries one: %s", metaBytes)
	}
}

func TestStoreFrameRejectsBadFrames(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), `field-`)
	handler := testFrameStore(prefix)

	for name, tc := range map[string]struct {
		method string
		target string
		body   []byte
		status int
	}{
		`get`:             {http.MethodGet, FramesPath + `?w=1&h=1`, nil, http.StatusMethodNotAllowed},
		`zero width`:      {http.MethodPost, FramesPath + `?w=0&h=2`, make([]byte, 8), http.StatusBadRequest},
		`byte mismatch`:   {http.MethodPost, FramesPath + `?w=2&h=2`, make([]byte, 8), http.StatusBadRequest},
		`unknown kind`:    {http.MethodPost, FramesPath + `?kind=sound&w=1&h=1`, make([]byte, 4), http.StatusBadRequest},
		`depth mismatch`:  {http.MethodPost, FramesPath + `?kind=depth&w=1&h=1`, make([]byte, 4), http.StatusBadRequest},
		`huge dimensions`: {http.MethodPost, FramesPath + `?w=100000&h=100000`, make([]byte, 8), http.StatusBadRequest},
		`file_id upper`:   {http.MethodPost, FramesPath + `?w=1&h=1&file_id=46B77308`, make([]byte, 4), http.StatusBadRequest},
		`file_id short`:   {http.MethodPost, FramesPath + `?w=1&h=1&file_id=46b7730`, make([]byte, 4), http.StatusBadRequest},
		`file_id long`:    {http.MethodPost, FramesPath + `?w=1&h=1&file_id=46b773080`, make([]byte, 4), http.StatusBadRequest},
		`file_id non-hex`: {http.MethodPost, FramesPath + `?w=1&h=1&file_id=46b7730g`, make([]byte, 4), http.StatusBadRequest},
		`file_id prefix`:  {http.MethodPost, FramesPath + `?w=1&h=1&file_id=0x46b773`, make([]byte, 4), http.StatusBadRequest},
		`file_id escape`:  {http.MethodPost, FramesPath + `?w=1&h=1&file_id=%22%0A%7Bx%7D`, make([]byte, 4), http.StatusBadRequest},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.target, bytes.NewReader(tc.body)))
		if rec.Code != tc.status {
			t.Errorf("%s: status = %d, want %d", name, rec.Code, tc.status)
		}
	}
	if pngs, _ := filepath.Glob(prefix + `*.png`); len(pngs) != 0 {
		t.Fatalf("rejected frames were stored: %v", pngs)
	}
}

// A session that stores nothing leaves no directory behind that looks as if
// it did.
func TestDataDirectoriesComeWithTheData(t *testing.T) {
	run := filepath.Join(t.TempDir(), `run`)
	frames, diag := filepath.Join(run, `frames`), filepath.Join(run, `diag`)
	handler := testFrameStore(frames + `/`)
	NewDiag(diag+`/`, log.New(io.Discard, ``, 0)).Register(handler)
	if _, err := os.Stat(run); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("before any data the directory gives %v, want it not to exist", err)
	}
	for _, tt := range []struct {
		target, body, dir string
	}{
		{FramesPath + `?w=1&h=1`, "\x00\x00\x00\x00", frames},
		{RecordsPath, `{"outcome":"no_finders"}`, diag},
	} {
		if _, err := os.Stat(tt.dir); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s before its data: %v, want it not to exist", tt.dir, err)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, tt.target, strings.NewReader(tt.body)))
		if rec.Code != http.StatusNoContent {
			t.Fatalf("%s: status %d, body %q", tt.target, rec.Code, rec.Body.String())
		}
		if entries, err := os.ReadDir(tt.dir); err != nil || len(entries) == 0 {
			t.Errorf("%s after its data: %d files, %v", tt.dir, len(entries), err)
		}
	}
}
