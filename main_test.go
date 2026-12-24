package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"io/fs"
	"log"
	"math/rand/v2"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/srlehn/serve/internal/modulestream"
	"github.com/srlehn/serve/jabstream"
)

func TestWebUICertificate(t *testing.T) {
	t.Run(`default certificate`, func(t *testing.T) {
		cert, err := webUICertificate(``, ``)
		if err != nil {
			t.Fatal(err)
		}
		if len(cert.Certificate) != 1 {
			t.Fatalf("generated certificate chain length = %d, want 1", len(cert.Certificate))
		}
	})

	t.Run(`certificate and key must be paired`, func(t *testing.T) {
		for _, paths := range [][2]string{{`cert.pem`, ``}, {``, `key.pem`}} {
			if _, err := webUICertificate(paths[0], paths[1]); err == nil {
				t.Fatalf("webUICertificate(%q, %q) succeeded, want an error", paths[0], paths[1])
			}
		}
	})

	t.Run(`loads configured pair`, func(t *testing.T) {
		generated, err := serverCert()
		if err != nil {
			t.Fatal(err)
		}
		keyDER, err := x509.MarshalPKCS8PrivateKey(generated.PrivateKey)
		if err != nil {
			t.Fatal(err)
		}
		certFile := filepath.Join(t.TempDir(), `cert.pem`)
		keyFile := filepath.Join(t.TempDir(), `key.pem`)
		if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: `CERTIFICATE`, Bytes: generated.Certificate[0]}), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: `PRIVATE KEY`, Bytes: keyDER}), 0o600); err != nil {
			t.Fatal(err)
		}

		loaded, err := webUICertificate(certFile, keyFile)
		if err != nil {
			t.Fatal(err)
		}
		if len(loaded.Certificate) != 1 {
			t.Fatalf("loaded certificate chain length = %d, want 1", len(loaded.Certificate))
		}
	})
}

func testServerWithOptions(t *testing.T, logger *log.Logger, browserLogging bool, uploadLimit int64, frameStorePrefix string) (*server, string) {
	t.Helper()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	srv, err := newServer(root.FS(), root, logger, browserLogging, uploadLimit, frameStorePrefix, ``)
	if err != nil {
		t.Fatal(err)
	}
	return srv, dir
}

func testServerWithLogging(t *testing.T, logger *log.Logger, browserLogging bool) (*server, string) {
	t.Helper()
	return testServerWithOptions(t, logger, browserLogging, 0, ``)
}

func testServerWithUploadLimit(t *testing.T, uploadLimit int64) (*server, string) {
	t.Helper()
	return testServerWithOptions(t, log.New(io.Discard, ``, 0), false, uploadLimit, ``)
}

func testServerWithFrameStore(t *testing.T, frameStorePrefix string) (*server, string) {
	t.Helper()
	return testServerWithOptions(t, log.New(io.Discard, ``, 0), false, 0, frameStorePrefix)
}

func testServer(t *testing.T) (*server, string) {
	t.Helper()
	return testServerWithLogging(t, log.New(io.Discard, ``, 0), false)
}

func uploadRequest(t *testing.T, target, name string, data []byte) *http.Request {
	t.Helper()
	return uploadFilesRequest(t, target, uploadFile{name: name, data: data})
}

type uploadFile struct {
	name string
	data []byte
}

func uploadBody(t *testing.T, files ...uploadFile) ([]byte, string) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for _, file := range files {
		part, err := mw.CreateFormFile(`file`, file.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(file.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return body.Bytes(), mw.FormDataContentType()
}

func uploadFilesRequest(t *testing.T, target string, files ...uploadFile) *http.Request {
	t.Helper()
	body, contentType := uploadBody(t, files...)
	req := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	req.Header.Set(`Content-Type`, contentType)
	return req
}

func TestUploadAllowsGitDirectoryAndReplacesFile(t *testing.T) {
	srv, dir := testServer(t)
	gitDir := filepath.Join(dir, `.git`)
	if err := os.Mkdir(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}

	for _, content := range []string{`first`, `second`} {
		rec := httptest.NewRecorder()
		srv.upload(rec, uploadRequest(t, `/upload?dir=.git`, `config`, []byte(content)))
		if rec.Code != http.StatusNoContent {
			t.Fatalf("upload status = %d, body %q", rec.Code, rec.Body.String())
		}
		got, err := os.ReadFile(filepath.Join(gitDir, `config`))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != content {
			t.Fatalf("uploaded content = %q, want %q", got, content)
		}
	}
}

func TestSymlinkDirectoryIsNotFollowed(t *testing.T) {
	srv, dir := testServer(t)
	realDir := filepath.Join(dir, `real`)
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realDir, `inside.txt`), []byte(`inside`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(`real`, filepath.Join(dir, `linked-dir`)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(filepath.Join(`real`, `inside.txt`), filepath.Join(dir, `linked-file.txt`)); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	srv.page(rec, httptest.NewRequest(http.MethodGet, `/linked-dir/`, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("symlink directory status = %d, want 404", rec.Code)
	}

	rec = httptest.NewRecorder()
	srv.upload(rec, uploadRequest(t, `/upload?dir=linked-dir`, `new.txt`, []byte(`new`)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("symlink directory upload status = %d, want 404", rec.Code)
	}
	if _, err := os.Stat(filepath.Join(realDir, `new.txt`)); !os.IsNotExist(err) {
		t.Fatalf("upload followed symlink directory: %v", err)
	}

	rec = httptest.NewRecorder()
	srv.qr(rec, httptest.NewRequest(http.MethodGet, `/qr/linked-dir/inside.txt`, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("symlink directory QR status = %d, want 404", rec.Code)
	}

	rec = httptest.NewRecorder()
	srv.page(rec, httptest.NewRequest(http.MethodGet, `/linked-file.txt`, nil))
	if rec.Code != http.StatusOK || rec.Body.String() != `inside` {
		t.Fatalf("symlink file response = %d %q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	srv.page(rec, httptest.NewRequest(http.MethodGet, `/`, nil))
	if !strings.Contains(rec.Body.String(), `symlink directory not served`) {
		t.Fatalf("directory listing does not explain skipped symlink: %q", rec.Body.String())
	}
}

func TestBadUploadDoesNotBreakLaterRequests(t *testing.T) {
	srv, _ := testServer(t)
	rec := httptest.NewRecorder()
	srv.upload(rec, uploadRequest(t, `/upload?dir=missing`, `file.txt`, []byte(`data`)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("bad upload status = %d, want 404", rec.Code)
	}

	rec = httptest.NewRecorder()
	srv.page(rec, httptest.NewRequest(http.MethodGet, `/`, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("request after bad upload = %d, want 200", rec.Code)
	}
}

func TestInterruptedUploadIsARequestErrorAndAtomic(t *testing.T) {
	var logs bytes.Buffer
	srv, dir := testServerWithLogging(t, log.New(&logs, ``, 0), false)
	target := filepath.Join(dir, `photo.png`)
	if err := os.WriteFile(target, []byte(`original`), 0o644); err != nil {
		t.Fatal(err)
	}

	data := bytes.Repeat([]byte(`x`), 4096)
	body, contentType := uploadBody(t, uploadFile{name: `photo.png`, data: data})
	body = body[:len(body)-len(data)/2]
	req := httptest.NewRequest(http.MethodPost, `/upload`, bytes.NewReader(body))
	req.Header.Set(`Content-Type`, contentType)
	rec := httptest.NewRecorder()
	srv.upload(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("interrupted upload status = %d, body %q", rec.Code, rec.Body.String())
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != `original` {
		t.Fatalf("destination after interrupted upload = %q, %v", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), `.serve-upload-`) {
			t.Fatalf("interrupted upload left temporary file %q", entry.Name())
		}
	}
	if got := logs.String(); !strings.Contains(got, `status=400 error="unexpected EOF"`) || strings.Contains(got, `status=500`) {
		t.Fatalf("interrupted upload log = %q", got)
	}

	rec = httptest.NewRecorder()
	srv.upload(rec, uploadRequest(t, `/upload`, `photo.png`, []byte(`complete`)))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("following upload status = %d, body %q", rec.Code, rec.Body.String())
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != `complete` {
		t.Fatalf("destination after complete upload = %q, %v", got, err)
	}
	if got := logs.String(); !strings.Contains(got, `upload path="photo.png" bytes=8`) {
		t.Fatalf("successful upload log = %q", got)
	}
}

func TestUploadLimitZeroIsUnlimited(t *testing.T) {
	srv, dir := testServerWithUploadLimit(t, 0)
	data := bytes.Repeat([]byte(`x`), 1<<20)
	rec := httptest.NewRecorder()
	srv.upload(rec, uploadRequest(t, `/upload`, `large.dat`, data))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("unlimited upload status = %d, body %q", rec.Code, rec.Body.String())
	}
	if info, err := os.Stat(filepath.Join(dir, `large.dat`)); err != nil || info.Size() != int64(len(data)) {
		t.Fatalf("unlimited upload size = %v, %v; want %d", info, err, len(data))
	}
}

func TestParseByteSize(t *testing.T) {
	tests := []struct {
		value string
		want  int64
	}{
		{`0`, 0},
		{`0 MB`, 0},
		{`1B`, 1},
		{`1KB`, 1000},
		{`500MB`, 500_000_000},
		{`1.5GB`, 1_500_000_000},
		{`1KiB`, 1 << 10},
		{`512MiB`, 512 << 20},
		{`2GiB`, 2 << 30},
		{` 2 gib `, 2 << 30},
		{`1TiB`, 1 << 40},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			got, err := parseByteSize(tt.value)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("parseByteSize(%q) = %d, want %d", tt.value, got, tt.want)
			}
		})
	}
}

func TestParseByteSizeRejectsInvalidValues(t *testing.T) {
	for _, value := range []string{``, `1`, `-1GB`, `MB`, `1XB`, `1.1B`, `100000000000000000000GiB`} {
		t.Run(value, func(t *testing.T) {
			if _, err := parseByteSize(value); err == nil {
				t.Fatalf("parseByteSize(%q) succeeded", value)
			}
		})
	}
}

func TestUploadLimitAcceptsExactRequestSize(t *testing.T) {
	body, contentType := uploadBody(t, uploadFile{name: `exact.txt`, data: []byte(`content`)})
	srv, dir := testServerWithUploadLimit(t, int64(len(body)))
	req := httptest.NewRequest(http.MethodPost, `/upload`, bytes.NewReader(body))
	req.Header.Set(`Content-Type`, contentType)
	rec := httptest.NewRecorder()
	srv.upload(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("exact-limit upload status = %d, body %q", rec.Code, rec.Body.String())
	}
	if got, err := os.ReadFile(filepath.Join(dir, `exact.txt`)); err != nil || string(got) != `content` {
		t.Fatalf("exact-limit upload = %q, %v", got, err)
	}
}

func TestUploadLimitIncludesMultipartOverhead(t *testing.T) {
	data := bytes.Repeat([]byte(`x`), 128)
	body, contentType := uploadBody(t, uploadFile{name: `overhead.dat`, data: data})
	srv, dir := testServerWithUploadLimit(t, int64(len(data)))
	req := httptest.NewRequest(http.MethodPost, `/upload`, bytes.NewReader(body))
	req.Header.Set(`Content-Type`, contentType)
	rec := httptest.NewRecorder()
	srv.upload(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("multipart-overhead status = %d, body %q", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, `overhead.dat`)); !os.IsNotExist(err) {
		t.Fatalf("multipart-overhead upload created destination: %v", err)
	}
}

func TestStreamingUploadLimitIsAtomicAndServerRecovers(t *testing.T) {
	data := bytes.Repeat([]byte(`x`), 4096)
	body, contentType := uploadBody(t, uploadFile{name: `photo.png`, data: data})
	limit := int64(len(body) - len(data)/2)
	srv, dir := testServerWithUploadLimit(t, limit)
	target := filepath.Join(dir, `photo.png`)
	if err := os.WriteFile(target, []byte(`original`), 0o644); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, `/upload`, bytes.NewReader(body))
	req.ContentLength = -1
	req.Header.Set(`Content-Type`, contentType)
	rec := httptest.NewRecorder()
	srv.upload(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("streaming oversized upload status = %d, body %q", rec.Code, rec.Body.String())
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != `original` {
		t.Fatalf("destination after oversized upload = %q, %v", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), `.serve-upload-`) {
			t.Fatalf("oversized upload left temporary file %q", entry.Name())
		}
	}

	rec = httptest.NewRecorder()
	srv.upload(rec, uploadRequest(t, `/upload`, `photo.png`, []byte(`complete`)))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("following upload status = %d, body %q", rec.Code, rec.Body.String())
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != `complete` {
		t.Fatalf("destination after following upload = %q, %v", got, err)
	}
}

func TestNewServerRejectsNegativeUploadLimit(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := newServer(root.FS(), root, log.New(io.Discard, ``, 0), false, -1, ``, ``); err == nil {
		t.Fatal("newServer accepted a negative upload limit")
	}
}

func TestStoreFrameRoundTrip(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), `field-`)
	srv, _ := testServerWithFrameStore(t, prefix)
	handler := srv.mux()

	// arbitrary alpha proves the store is lossless beyond the
	// opaque frames a real camera produces
	img := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	for i := range img.Pix {
		img.Pix[i] = uint8(i * 7)
	}
	target := frameStorePath + `?w=3&h=2&vw=6&vh=4&zoom=2.00&crop=1.33&backend=jab&t=1721&seq=5&dropped=2&file_id=46b77308`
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
	if meta.FileID != `46b77308` {
		t.Fatalf("metadata file_id = %q, want 46b77308", meta.FileID)
	}
}

func TestStoreFrameWithoutFileID(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), `field-`)
	srv, _ := testServerWithFrameStore(t, prefix)
	rec := httptest.NewRecorder()
	srv.mux().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, frameStorePath+`?w=1&h=1`, bytes.NewReader(make([]byte, 4))))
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
	srv, _ := testServerWithFrameStore(t, prefix)
	handler := srv.mux()

	for name, tc := range map[string]struct {
		method string
		target string
		body   []byte
		status int
	}{
		`get`:             {http.MethodGet, frameStorePath + `?w=1&h=1`, nil, http.StatusMethodNotAllowed},
		`zero width`:      {http.MethodPost, frameStorePath + `?w=0&h=2`, make([]byte, 8), http.StatusBadRequest},
		`byte mismatch`:   {http.MethodPost, frameStorePath + `?w=2&h=2`, make([]byte, 8), http.StatusBadRequest},
		`huge dimensions`: {http.MethodPost, frameStorePath + `?w=100000&h=100000`, make([]byte, 8), http.StatusBadRequest},
		`file_id upper`:   {http.MethodPost, frameStorePath + `?w=1&h=1&file_id=46B77308`, make([]byte, 4), http.StatusBadRequest},
		`file_id short`:   {http.MethodPost, frameStorePath + `?w=1&h=1&file_id=46b7730`, make([]byte, 4), http.StatusBadRequest},
		`file_id long`:    {http.MethodPost, frameStorePath + `?w=1&h=1&file_id=46b773080`, make([]byte, 4), http.StatusBadRequest},
		`file_id non-hex`: {http.MethodPost, frameStorePath + `?w=1&h=1&file_id=46b7730g`, make([]byte, 4), http.StatusBadRequest},
		`file_id prefix`:  {http.MethodPost, frameStorePath + `?w=1&h=1&file_id=0x46b773`, make([]byte, 4), http.StatusBadRequest},
		`file_id escape`:  {http.MethodPost, frameStorePath + `?w=1&h=1&file_id=%22%0A%7Bx%7D`, make([]byte, 4), http.StatusBadRequest},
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
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	run := filepath.Join(t.TempDir(), `run`)
	frames, diag := filepath.Join(run, `frames`), filepath.Join(run, `diag`)
	srv, err := newServer(root.FS(), root, log.New(io.Discard, ``, 0), false, 0, frames+`/`, diag+`/`)
	if err != nil {
		t.Fatal(err)
	}
	handler := srv.mux()
	if _, err := os.Stat(run); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("before any data the directory gives %v, want it not to exist", err)
	}
	for _, tt := range []struct {
		target, body, dir string
	}{
		{frameStorePath + `?w=1&h=1`, "\x00\x00\x00\x00", frames},
		{decoderDiagPath, `{"outcome":"no_finders"}`, diag},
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

func TestStoreFrameRouteNeedsFlag(t *testing.T) {
	srv, _ := testServer(t)
	rec := httptest.NewRecorder()
	srv.mux().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, frameStorePath+`?w=1&h=1`, bytes.NewReader(make([]byte, 4))))
	if rec.Code == http.StatusNoContent {
		t.Fatal("frame store responded without --store-frames")
	}
	if rec.Code < http.StatusBadRequest {
		t.Fatalf("frame store fallthrough status = %d, want an error", rec.Code)
	}
}

// An upload that may not replace anything stores what it can and names
// the files it left alone, also one that appeared after the client
// looked and a name that the request itself holds twice.
func TestUploadWithoutReplacing(t *testing.T) {
	srv, dir := testServer(t)
	if err := os.WriteFile(filepath.Join(dir, `theirs.txt`), []byte(`theirs`), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	srv.upload(rec, uploadFilesRequest(t, `/upload?replace=false`,
		uploadFile{name: `theirs.txt`, data: []byte(`mine`)},
		uploadFile{name: `new.txt`, data: []byte(`first`)},
		uploadFile{name: `new.txt`, data: []byte(`second`)},
		uploadFile{name: `last.txt`, data: []byte(`last`)},
	))
	if body := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusConflict || body != `not replaced: theirs.txt, new.txt` {
		t.Errorf("upload = %d %q, want 409 naming both files", rec.Code, body)
	}
	for name, want := range map[string]string{`theirs.txt`: `theirs`, `new.txt`: `first`, `last.txt`: `last`} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", name, got, err, want)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 3 {
		t.Errorf("%d entries, %v; want the 3 files and no temporary one", len(entries), err)
	}

	rec = httptest.NewRecorder()
	srv.upload(rec, uploadRequest(t, `/upload?replace=perhaps`, `x.txt`, []byte(`x`)))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("a bad replace value gave %d, want 400", rec.Code)
	}
}

// Of uploads that take the same free name at once, one gets it.
func TestConcurrentUploadsWithoutReplacing(t *testing.T) {
	srv, dir := testServer(t)
	const uploads = 16
	codes := make([]int, uploads)
	var wg sync.WaitGroup
	for i := range uploads {
		req := uploadRequest(t, `/upload?replace=false`, `same.txt`, []byte{byte('a' + i)})
		wg.Go(func() {
			rec := httptest.NewRecorder()
			srv.upload(rec, req)
			codes[i] = rec.Code
		})
	}
	wg.Wait()
	got, err := os.ReadFile(filepath.Join(dir, `same.txt`))
	if err != nil || len(got) != 1 {
		t.Fatalf("stored %q, %v", got, err)
	}
	for i, code := range codes {
		want := http.StatusConflict
		if got[0] == byte('a'+i) {
			want = http.StatusNoContent
		}
		if code != want {
			t.Errorf("upload %c = %d, want %d with %s stored", 'a'+i, code, want, got)
		}
	}
}

func TestUploadStoresMultipleFiles(t *testing.T) {
	srv, dir := testServer(t)
	rec := httptest.NewRecorder()
	srv.upload(rec, uploadFilesRequest(t, `/upload`,
		uploadFile{name: `one.txt`, data: []byte(`one`)},
		uploadFile{name: `two.txt`, data: []byte(`second`)},
	))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("multi-file upload status = %d, body %q", rec.Code, rec.Body.String())
	}
	for name, want := range map[string]string{`one.txt`: `one`, `two.txt`: `second`} {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(got) != want {
			t.Errorf("uploaded %s = %q, %v; want %q", name, got, err, want)
		}
	}
}

// The log has one line for each file that the server came to, with its
// name quoted and nothing of its content, however the upload ends.
func TestUploadLogNamesEachFile(t *testing.T) {
	const content = `secret content`
	hostile := "a\n\x1b[2J\u202eupload path=\"b\" bytes=1"
	part := func(name, data string) string {
		return "--limit\r\nContent-Disposition: form-data; name=\"file\"; filename*=UTF-8''" +
			strings.ReplaceAll(url.QueryEscape(name), `+`, `%20`) + "\r\n\r\n" + data + "\r\n"
	}
	const end = "--limit--\r\n"
	good := part(`good.txt`, content)
	for _, tt := range []struct {
		name, body string
		limit      int64
		status     int
		log        []string
	}{
		{`successful`, good + part(hostile, content) + end, 0, http.StatusNoContent, []string{
			`upload path="good.txt" bytes=14`,
			`upload path="a\n\x1b[2J\u202eupload path=\"b\" bytes=1" bytes=14`,
		}},
		{`partial`, good + part(`taken.txt`, content) + part(`last.txt`, content) + end, 0, http.StatusConflict, []string{
			`upload path="good.txt" bytes=14`,
			`upload path="taken.txt" error="file already exists"`,
			`upload path="last.txt" bytes=14`,
		}},
		{`rejected name`, good + part(`..`, content) + part(`last.txt`, content) + end, 0, http.StatusBadRequest, []string{
			`upload path="good.txt" bytes=14`,
			`upload path=".." error="invalid argument"`,
			`request method="POST" path="/upload" status=400 error="invalid argument"`,
		}},
		{`too long`, good + part(`long.txt`, strings.Repeat(content, 1000)) + end, 1000, http.StatusRequestEntityTooLarge, []string{
			`upload path="good.txt" bytes=14`,
			`upload path="long.txt" error="http: request body too large"`,
			`request method="POST" path="/upload" status=413 error="http: request body too large"`,
		}},
		{`interrupted in a file`, good + strings.TrimSuffix(part(hostile, content), "\r\n"), 0, http.StatusBadRequest, []string{
			`upload path="good.txt" bytes=14`,
			`upload path="a\n\x1b[2J\u202eupload path=\"b\" bytes=1" error="unexpected EOF"`,
			`request method="POST" path="/upload" status=400 error="unexpected EOF"`,
		}},
		{`interrupted between files`, good, 0, http.StatusBadRequest, []string{
			`upload path="good.txt" error="unexpected EOF"`,
			`request method="POST" path="/upload" status=400 error="unexpected EOF"`,
		}},
		{`malformed`, good + "--limit " + content + "\r\n" + end, 0, http.StatusBadRequest, []string{
			`upload path="good.txt" bytes=14`,
			`request method="POST" path="/upload" status=400 error="malformed multipart body"`,
		}},
		{`malformed header`, good + "--limit\r\n" + content + "\r\n\r\n" + end, 0, http.StatusBadRequest, []string{
			`upload path="good.txt" bytes=14`,
			`request method="POST" path="/upload" status=400 error="malformed multipart body"`,
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			srv, dir := testServerWithOptions(t, log.New(&logs, ``, 0), false, tt.limit, ``)
			if err := os.WriteFile(filepath.Join(dir, `taken.txt`), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, `/upload?replace=false`, strings.NewReader(tt.body))
			req.ContentLength = -1
			req.Header.Set(`Content-Type`, `multipart/form-data; boundary=limit`)
			rec := httptest.NewRecorder()
			srv.upload(rec, req)
			if rec.Code != tt.status {
				t.Errorf("status = %d %q, want %d", rec.Code, rec.Body.String(), tt.status)
			}
			if got, want := logs.String(), strings.Join(tt.log, "\n")+"\n"; got != want {
				t.Errorf("log:\n%swant:\n%s", got, want)
			}
		})
	}
}

func TestDirectoryListingEscapesFileURLs(t *testing.T) {
	srv, dir := testServer(t)
	name := `what?# %.txt`
	if err := os.WriteFile(filepath.Join(dir, name), []byte(`content`), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	srv.page(rec, httptest.NewRequest(http.MethodGet, `/`, nil))
	want := `href="` + url.PathEscape(name) + `"`
	if !strings.Contains(rec.Body.String(), want) {
		t.Fatalf("listing does not contain %q: %q", want, rec.Body.String())
	}
}

func TestServerReadSideUsesProvidedFS(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, `root-only.txt`), []byte(`wrong tree`), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	srv, err := newServer(
		fstest.MapFS{`virtual.txt`: {Data: []byte(`virtual tree`)}},
		root,
		log.New(io.Discard, ``, 0),
		false,
		0,
		``,
		``,
	)
	if err != nil {
		t.Fatal(err)
	}
	if srv.archiveRoot != nil {
		t.Fatal("writable root was incorrectly associated with a different read filesystem")
	}

	rec := httptest.NewRecorder()
	srv.page(rec, httptest.NewRequest(http.MethodGet, `/virtual.txt`, nil))
	if rec.Code != http.StatusOK || rec.Body.String() != `virtual tree` {
		t.Fatalf("virtual file response = %d %q", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.page(rec, httptest.NewRequest(http.MethodGet, `/root-only.txt`, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("writable-root-only file status = %d, want 404", rec.Code)
	}
}

func TestServerWithoutUploadRootIsReadOnly(t *testing.T) {
	srv, err := newServer(
		fstest.MapFS{`upload`: {Data: []byte(`ordinary file`)}},
		nil,
		log.New(io.Discard, ``, 0),
		false,
		0,
		``,
		``,
	)
	if err != nil {
		t.Fatal(err)
	}
	handler := srv.mux()

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, `/`, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("read-only listing status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, unwanted := range []string{`id="uploadForm"`, `uploadForm.addEventListener`} {
		if strings.Contains(body, unwanted) {
			t.Errorf("read-only listing contains %q", unwanted)
		}
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, `/upload`, nil))
	if rec.Code != http.StatusOK || rec.Body.String() != `ordinary file` {
		t.Fatalf("read-only /upload file response = %d %q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, `/upload`, nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("read-only upload POST status = %d, want 405", rec.Code)
	}
}

func TestHTTPSPageURLReplacesPortAndPreservesTarget(t *testing.T) {
	tests := []struct {
		target string
		host   string
		want   string
	}{
		{`http://serve.test:8000/dir/?sort=name`, `serve.test:8000`, `https://serve.test:8443/dir/?sort=name`},
		{`http://[2001:db8::1]:8000/a%20b`, `[2001:db8::1]:8000`, `https://[2001:db8::1]:8443/a%20b`},
		{`http://serve.test:8000/a%2Fb?`, `serve.test:8000`, `https://serve.test:8443/a%2Fb?`},
		{`http://localhost/plain`, `localhost`, `https://localhost:8443/plain`},
	}
	for _, tt := range tests {
		req := httptest.NewRequest(http.MethodGet, tt.target, nil)
		req.Host = tt.host
		if got := httpsPageURL(req); got != tt.want {
			t.Errorf("httpsPageURL(%q, host %q) = %q, want %q", tt.target, tt.host, got, tt.want)
		}
	}
}

func TestListingFileIconClassification(t *testing.T) {
	tests := []struct {
		name string
		want listingIcon
	}{
		{`README`, listingIconText},
		{`go.mod`, listingIconText},
		{`notes.TXT`, listingIconText},
		{`photo.jpeg`, listingIconImage},
		{`clip.mp4`, listingIconVideo},
		{`recording.flac`, listingIconAudio},
		{`manual.pdf`, listingIconDocument},
		{`drawing.svg`, listingIconImage},
		{`data.bin`, listingIconFile},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := listingFileIcon(tt.name); got != tt.want {
				t.Fatalf("listingFileIcon(%q) = %q, want %q", tt.name, got, tt.want)
			}
		})
	}
}

func TestDirectoryListingUsesFileTypeIconSprite(t *testing.T) {
	srv, dir := testServer(t)
	if err := os.Mkdir(filepath.Join(dir, `subdir`), 0o755); err != nil {
		t.Fatal(err)
	}
	files := []string{`notes.txt`, `photo.png`, `clip.mp4`, `song.mp3`, `manual.pdf`, `data.bin`}
	for _, name := range files {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	rec := httptest.NewRecorder()
	srv.page(rec, httptest.NewRequest(http.MethodGet, `/`, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("listing status = %d, body %q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, icon := range []listingIcon{
		listingIconFolder,
		listingIconText,
		listingIconImage,
		listingIconVideo,
		listingIconAudio,
		listingIconDocument,
		listingIconFile,
	} {
		if want := `href="#file-icon-` + string(icon) + `"`; !strings.Contains(body, want) {
			t.Errorf("listing does not use %q", want)
		}
	}
	if got, want := strings.Count(body, `class="file-type-icon"`), len(files)+2; got != want {
		t.Errorf("file icon count = %d, want %d", got, want)
	}
	if !strings.Contains(body, `class="icon-sprite" aria-hidden="true"`) {
		t.Error("icon sprite is not hidden from assistive technology")
	}
	if !strings.Contains(body, `class="file-type-icon" viewBox="0 0 16 16" width="16" height="16"`) {
		t.Error("file type icons do not have intrinsic dimensions")
	}
	if !strings.Contains(body, `class="barcode-transfer qr-transfer"`) ||
		!strings.Contains(body, `<svg viewBox="0 0 16 16" width="16" height="16" aria-hidden="true">`) {
		t.Error("QR transfer icons do not have intrinsic dimensions")
	}
}

func TestDirectoryListingSortsFoldersBeforeFiles(t *testing.T) {
	srv, dir := testServer(t)
	for _, name := range []string{`z-folder`, `m-folder`} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{`a-file.txt`, `b-file.txt`} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(`z-folder`, filepath.Join(dir, `n-linked-folder`)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	rec := httptest.NewRecorder()
	srv.page(rec, httptest.NewRequest(http.MethodGet, `/`, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("listing status = %d, body %q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	last := -1
	for _, name := range []string{
		`m-folder`,
		`n-linked-folder`,
		`z-folder`,
		`a-file.txt`,
		`b-file.txt`,
	} {
		index := strings.Index(body, name)
		if index < 0 {
			t.Fatalf("listing omits %q", name)
		}
		if index <= last {
			t.Fatalf("%q is out of order in listing", name)
		}
		last = index
	}
	if strings.Contains(body, `href="n-linked-folder`) {
		t.Error("directory symlink is navigable")
	}
}

func TestRawFilesUseSafeContentTypes(t *testing.T) {
	srv, dir := testServer(t)
	tests := []struct {
		name        string
		content     []byte
		contentType string
	}{
		{`page.html`, []byte(`<!doctype html><h1>active</h1>`), `text/plain; charset=utf-8`},
		{`page.html.template`, []byte(`<h1>{{.Value}}</h1>`), `text/plain; charset=utf-8`},
		{`script.js`, []byte(`alert('active')`), `text/plain; charset=utf-8`},
		{`drawing.svg`, []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`), `text/plain; charset=utf-8`},
		{`unknown.data`, []byte(`<h1>sniffed markup</h1>`), `text/plain; charset=utf-8`},
		{`photo.png`, []byte("\x89PNG\r\n\x1a\n"), `image/png`},
		{`manual.pdf`, []byte("%PDF-1.7\n"), `application/pdf`},
		{`blob.bin`, []byte{0, 1, 2, 3}, `application/octet-stream`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(dir, tt.name), tt.content, 0o644); err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			srv.page(rec, httptest.NewRequest(http.MethodGet, `/`+tt.name, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("raw file status = %d", rec.Code)
			}
			if got := rec.Header().Get(`Content-Type`); got != tt.contentType {
				t.Fatalf("raw file content type = %q, want %q", got, tt.contentType)
			}
			if got := rec.Header().Get(`X-Content-Type-Options`); got != `nosniff` {
				t.Fatalf("X-Content-Type-Options = %q", got)
			}
			if !bytes.Equal(rec.Body.Bytes(), tt.content) {
				t.Fatalf("raw file body = %q", rec.Body.Bytes())
			}
		})
	}

	rec := httptest.NewRecorder()
	srv.page(rec, httptest.NewRequest(http.MethodGet, `/`, nil))
	if got := rec.Header().Get(`Content-Type`); got != `text/html; charset=utf-8` {
		t.Fatalf("generated page content type = %q", got)
	}
}

func TestResponsiveDirectoryPage(t *testing.T) {
	srv, dir := testServer(t)
	name := `a & b`
	if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name, `test.txt`), make([]byte, 1536), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	srv.page(rec, httptest.NewRequest(http.MethodGet, `http://serve.test:8000/a%20&%20b/`, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("page status = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<html lang="en">`,
		`href="/a%20&amp;%20b/" aria-current="page">a &amp; b`,
		`id="uploadTitle">Upload to /a &amp; b/`,
		`href="test.txt" download`,
		`data-size="1536"`,
		`title="1536 bytes">1.5 KiB`,
		`id="sortSize"`,
		`id="archiveNotices"`,
		`href="/style.css"`,
		`id="connectAddress" href="http://serve.test:8000/a%20&amp;%20b/"`,
		`id="closeSenderButton" title="Close sender" aria-label="Close sender"`,
		`<canvas role="img"`,
		`id="developerMode"`,
		`id="cancelUpload"`,
		`class="received-summary" hidden`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page does not contain %q", want)
		}
	}
	if strings.Contains(body, `class="split left"`) {
		t.Error("page still reserves a separate upload pane")
	}
	for _, unwanted := range []string{`id="localFile"`, `const offlineAssets =`, `function offlineWorker(`} {
		if strings.Contains(body, unwanted) {
			t.Errorf("server page contains standalone-only UI: %q", unwanted)
		}
	}
}

func TestRootHasNoBreadcrumbs(t *testing.T) {
	srv, dir := testServer(t)
	if err := os.MkdirAll(filepath.Join(dir, `a`, `b`), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		`/`:     ``,
		`/a/`:   `<a href="/">Root</a><a href="/a/" aria-current="page">a</a>`,
		`/a/b/`: `<a href="/">Root</a><a href="/a/">a</a><a href="/a/b/" aria-current="page">b</a>`,
	} {
		rec := httptest.NewRecorder()
		srv.page(rec, httptest.NewRequest(http.MethodGet, path, nil))
		_, nav, found := strings.Cut(rec.Body.String(), `<nav class="breadcrumbs"`)
		if found != (want != ``) || !strings.Contains(nav, want) {
			t.Errorf("%s: breadcrumbs %t, want %q", path, found, want)
		}
	}
}

func TestUploadPageUsesControlledSubmission(t *testing.T) {
	srv, _ := testServer(t)
	rec := httptest.NewRecorder()
	srv.page(rec, httptest.NewRequest(http.MethodGet, `/`, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("page status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`id="uploadForm"`,
		`id="uploadStatus"`,
		`uploadForm.addEventListener('submit'`,
		`request.upload.addEventListener('progress'`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page does not contain %q", want)
		}
	}
	for _, unwanted := range []string{`target="dummyFrame"`, `<iframe`} {
		if strings.Contains(body, unwanted) {
			t.Errorf("page still contains %q", unwanted)
		}
	}
	for _, want := range []string{`id="jabOptions"`, `id="jabFPS"`, `id="jabModule" type="number"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page does not contain %q", want)
		}
	}
	if len(jabstream.SupportedColors()) > 2 {
		for _, want := range []string{`id="jabColors"`, `JAB Code colors`, `id="optionPicker"`} {
			if !strings.Contains(body, want) {
				t.Errorf("high-color page does not contain %q", want)
			}
		}
	} else if strings.Contains(body, `id="jabColors"`) {
		t.Error("ISO-only page contains the high-color selector")
	}
}

func TestCameraScannerProvidesRecoveryUI(t *testing.T) {
	srv, _ := testServer(t)
	handler := srv.mux()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, `http://serve.test:8000/?target=file`, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("page status = %d, body %q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`data-https-url="https://serve.test:8443/?target=file"`,
		`data-scanner-id="qr"`,
		`data-worker-url="/qrworker.js"`,
		`data-idle-prompt="point the camera at the QR codes"`,
		`data-transfer-label="QR"`,
		`aria-label="Receive a file by camera"`,
		`aria-label="received QR stream frames"`,
		`<strong id="camera-title">receive QR stream</strong>`,
		`class="camera-dialog"`,
		`class="scan-guide"`,
		`class="frame-progress"`,
		`class="camera-actions" hidden`,
		`class="save"`,
		`class="restart"`,
		`location.assign(cameraButton.dataset.httpsUrl)`,
		`let scannerBackend = Object.freeze({`,
		`worker = new Worker(workerURL)`,
		`class="scanner-choice"`,
		`class="scanner-choice-button"`,
		`data-worker-url="/jabworker.js"`,
		`data-dialog-title="receive JAB Code stream"`,
		`function openScanner()`,
		`function selectScanner(button)`,
		`cameraButton.addEventListener('click', openScanner)`,
		`video.setAttribute('aria-label', scannerBackend.idlePrompt)`,
		`if (worker !== scanWorker) return`,
		`worker.addEventListener('messageerror'`,
		`if (result.recoverable)`,
		`function restartDecoder()`,
		`const have = Math.min(total, Math.max(0, Number(result.have) || 0))`,
		`scanBusy = false`,
		`cameraGeneration++`,
		`clearInterval(scanTimer)`,
		`if (worker) worker.terminate()`,
		`if (camStream) for (const t of camStream.getTracks()) t.stop()`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("scanner page does not contain %q", want)
		}
	}
	if strings.Contains(body, `location.hostname + ':8443'`) {
		t.Error("scanner page still constructs the HTTPS port in JavaScript")
	}

	for path, scanFunc := range map[string]string{
		`/qrworker.js`:  `qrstreamScanFrame`,
		`/jabworker.js`: `jabstreamScanFrame`,
	} {
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", path, rec.Code)
		}
		worker := rec.Body.String()
		for _, want := range []string{
			scanFunc,
			`if (result.error)`,
			`recoverable: Boolean(result.recoverable)`,
			`recoverable: false`,
		} {
			if !strings.Contains(worker, want) {
				t.Errorf("%s does not contain %q", path, want)
			}
		}
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, `/jabstream.wasm`, nil))
	if rec.Code != http.StatusOK || rec.Header().Get(`Content-Type`) != `application/wasm` {
		t.Fatalf("jab wasm response = %d %q", rec.Code, rec.Header().Get(`Content-Type`))
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, `/style.css`, nil))
	styles := rec.Body.String()
	for _, want := range []string{`100dvh`, `object-fit: contain`, `[hidden]`, `.scanner-choice-button`} {
		if !strings.Contains(styles, want) {
			t.Errorf("scanner styles do not contain %q", want)
		}
	}
}

func TestQRScannerBackendDescriptor(t *testing.T) {
	want := scannerBackend{
		ID:            `qr`,
		IconID:        `action-icon-qr`,
		WorkerURL:     `/qrworker.js`,
		DialogTitle:   `receive QR stream`,
		IdlePrompt:    `point the camera at the QR codes`,
		TransferLabel: `QR`,
	}
	if got := qrScannerBackend(false); got != want {
		t.Fatalf("QR scanner descriptor = %#v, want %#v", got, want)
	}
	want.WorkerURL += `?log=1`
	if got := qrScannerBackend(true); got != want {
		t.Fatalf("logged QR scanner descriptor = %#v, want %#v", got, want)
	}
}

func TestConfiguredTransferBackends(t *testing.T) {
	backends := configuredTransferBackends(false)
	if len(backends) != 2 {
		t.Fatalf("configured backends = %d, want 2", len(backends))
	}
	qr := backends[0]
	if !qr.SenderAvailable || !qr.ScannerAvailable || qr.ID != `qr` ||
		qr.SenderPathPrefix != `/qr/` || qr.WasmURL != `/qrstream.wasm` ||
		qr.Scanner != qrScannerBackend(false) {
		t.Fatalf("QR backend = %#v", qr)
	}
	jab := backends[1]
	if !jab.SenderAvailable || !jab.ScannerAvailable || jab.ID != `jab` ||
		jab.SenderPathPrefix != `/jab/` || jab.WasmURL != `/jabstream.wasm` ||
		jab.Scanner != jabScannerBackend(false) {
		t.Fatalf("JAB backend = %#v", jab)
	}
	if jab.Scanner.WorkerURL != `/jabworker.js` {
		t.Fatalf("JAB worker URL = %q", jab.Scanner.WorkerURL)
	}

	scanners := availableScanners(backends)
	if len(scanners) != 2 || scanners[0].ID != `qr` || scanners[1].ID != `jab` {
		t.Fatalf("available scanners = %#v", scanners)
	}
	for i := range backends {
		backends[i].ScannerAvailable = false
	}
	if scanners := availableScanners(backends); len(scanners) != 0 {
		t.Fatalf("scanners from unavailable backends: %#v", scanners)
	}
}

func TestTransferActionsRendered(t *testing.T) {
	srv, dir := testServer(t)
	name := `a & b.txt`
	if err := os.WriteFile(filepath.Join(dir, name), []byte(`content`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, `sub dir`), 0o755); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	srv.page(rec, httptest.NewRequest(http.MethodGet, `/`, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("page status = %d, body %q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	escaped := func(prefix, path string) string {
		href := (&url.URL{Path: prefix + path}).EscapedPath()
		return strings.ReplaceAll(href, `&`, `&amp;`)
	}
	for _, want := range []string{
		// file actions for both senders
		`class="barcode-transfer qr-transfer"`,
		`class="barcode-transfer jab-transfer"`,
		`data-transport-id="qr"`,
		`data-transport-id="jab"`,
		`href="` + escaped(`/qr/`, name) + `"`,
		`href="` + escaped(`/jab/`, name) + `"`,
		`aria-label="transfer a &amp; b.txt via QR codes"`,
		`aria-label="transfer a &amp; b.txt via JAB Code"`,
		// directory archive stream actions with combined icons
		`href="` + escaped(`/qr/`, `sub dir`) + `"`,
		`href="` + escaped(`/jab/`, `sub dir`) + `"`,
		`aria-label="transfer sub dir as a compressed archive via QR codes"`,
		`aria-label="transfer sub dir as a compressed archive via JAB Code"`,
		`href="#action-icon-qr-archive"`,
		`href="#action-icon-jab-archive"`,
		// current-directory stream actions beside the archive control
		`class="file-entry current-directory"`,
		`class="row-actions"`,
		`download title="Download file"`,
		`href="#action-icon-download"`,
		`href="/qr/"`,
		`href="/jab/"`,
		`aria-label="transfer this directory as a compressed archive via QR codes"`,
		`aria-label="transfer this directory as a compressed archive via JAB Code"`,
		// shared dialog handling
		`document.querySelectorAll('.barcode-transfer')`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page does not contain %q", want)
		}
	}
	// QR stays the initial scanner; the chooser offers both symbologies
	if !strings.Contains(body, `data-scanner-id="qr"`) {
		t.Error("page does not select the QR scanner initially")
	}
	for _, want := range []string{
		`class="scanner-choice"`,
		`class="scanner-choice-button"`,
		`class="scanner-choice-label"`,
		`data-scanner-id="jab"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page does not contain %q", want)
		}
	}
}

func TestHandlerMethodsAndOrigins(t *testing.T) {
	srv, _ := testServer(t)
	rec := httptest.NewRecorder()
	srv.page(rec, httptest.NewRequest(http.MethodPost, `/`, nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get(`Allow`) != `GET, HEAD` {
		t.Fatalf("wrong-method response = %d Allow=%q", rec.Code, rec.Header().Get(`Allow`))
	}

	req := uploadRequest(t, `/upload`, `file.txt`, []byte(`data`))
	req.Host = `host.example:8000`
	req.Header.Set(`Origin`, `https://host.example:8000`)
	rec = httptest.NewRecorder()
	srv.upload(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin upload status = %d, want 403", rec.Code)
	}
}

func TestBrowserLoggingDisabled(t *testing.T) {
	srv, _ := testServer(t)
	handler := srv.mux()

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, `/log`, strings.NewReader(`message`)))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("disabled log endpoint status = %d, want 405", rec.Code)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, `/`, nil))
	body := rec.Body.String()
	if strings.Contains(body, `fetch('/log'`) || strings.Contains(body, `log=1`) {
		t.Fatalf("disabled page contains browser logging code: %q", body)
	}
}

func TestBrowserLoggingEnabledAndDefensive(t *testing.T) {
	var logs bytes.Buffer
	srv, _ := testServerWithLogging(t, log.New(&logs, ``, 0), true)
	handler := srv.mux()

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, `/`, nil))
	body := rec.Body.String()
	if !strings.Contains(body, `fetch('/log'`) ||
		!strings.Contains(body, `data-worker-url="/qrworker.js?log=1"`) {
		t.Fatalf("enabled page omits browser logging code: %q", body)
	}

	req := httptest.NewRequest(http.MethodPost, `http://serve.test/log`, strings.NewReader("scanner ready\nforged line"))
	req.Header.Set(`Origin`, `http://serve.test`)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("log status = %d, body %q", rec.Code, rec.Body.String())
	}
	if got := logs.String(); !strings.Contains(got, `browser message="scanner ready\nforged line"`) || strings.Contains(got, "\nforged line") {
		t.Fatalf("browser log was not safely quoted: %q", got)
	}

	req = httptest.NewRequest(http.MethodPost, `http://serve.test/log`, strings.NewReader(`cross origin`))
	req.Header.Set(`Origin`, `https://other.test`)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin log status = %d, want 403", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, `http://serve.test/log`, strings.NewReader(strings.Repeat(`x`, maxClientLog+1)))
	req.Header.Set(`Origin`, `http://serve.test`)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized log status = %d, want 413", rec.Code)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, `/log`, nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get(`Allow`) != http.MethodPost {
		t.Fatalf("wrong-method log response = %d Allow=%q", rec.Code, rec.Header().Get(`Allow`))
	}
}

func TestQRRejectsOversizedFile(t *testing.T) {
	srv, dir := testServer(t)
	f, err := os.Create(filepath.Join(dir, `large.bin`))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxBarcodeFileSize + 1); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	srv.qr(rec, httptest.NewRequest(http.MethodGet, `/qr/large.bin`, nil))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized QR status = %d, want 413", rec.Code)
	}
}

func TestTunnelInterface(t *testing.T) {
	for _, tt := range []struct {
		name   string
		flags  net.Flags
		tunnel bool
	}{
		{`eth0`, net.FlagUp | net.FlagBroadcast, false},
		{`wlan0`, net.FlagUp | net.FlagBroadcast, false},
		{`enp3s0`, net.FlagUp, false},
		{`tailscale0`, net.FlagUp | net.FlagPointToPoint, true},
		{`wg0`, net.FlagUp | net.FlagPointToPoint, true},
		{`tun0`, net.FlagUp, true},
		{`tap1`, net.FlagUp, true},
		{`utun3`, net.FlagUp, true},
		{`zt7nnig26`, net.FlagUp, true},
		{`ppp0`, net.FlagUp, true},
	} {
		if got := tunnelInterface(tt.name, tt.flags); got != tt.tunnel {
			t.Errorf("tunnelInterface(%q, %v) = %t, want %t", tt.name, tt.flags, got, tt.tunnel)
		}
	}
}

func TestCollectHostCandidates(t *testing.T) {
	ifaces := []ifaceAddrs{
		{name: `lo`, class: classWired, ips: []net.IP{net.ParseIP(`127.0.0.1`), net.ParseIP(`::1`)}},
		{name: `eth0`, class: classWired, ips: []net.IP{
			net.ParseIP(`192.168.1.5`),
			net.ParseIP(`fe80::1`),
			net.ParseIP(`2001:db8::5`),
		}},
		{name: `tailscale0`, class: classTunnel, ips: []net.IP{
			net.ParseIP(`100.64.0.3`),
			net.ParseIP(`fd7a:115c:a1e0::3`),
		}},
		{name: `virbr0`, class: classVirtual, ips: []net.IP{net.ParseIP(`192.168.122.1`)}},
		{name: `wlan0`, class: classWireless, ips: []net.IP{
			net.ParseIP(`10.0.0.7`),
			net.ParseIP(`10.0.0.7`), // duplicate must not repeat
		}},
	}
	// wlan0 is Wi-Fi so it leads regardless of listing order; the
	// wired addresses follow, then the tunnel, then the virtual bridge
	// last (kept for the terminal and certificate, not the page QR).
	got := collectHostCandidates(net.ParseIP(`10.0.0.7`), ifaces)
	want := []hostCandidate{
		{host: `10.0.0.7`, iface: `wlan0`, class: classWireless},
		{host: `192.168.1.5`, iface: `eth0`, class: classWired},
		{host: `[2001:db8::5]`, iface: `eth0`, class: classWired},
		{host: `100.64.0.3`, iface: `tailscale0`, class: classTunnel},
		{host: `[fd7a:115c:a1e0::3]`, iface: `tailscale0`, class: classTunnel},
		{host: `192.168.122.1`, iface: `virbr0`, class: classVirtual},
		{host: `localhost`},
	}
	if len(got) != len(want) {
		t.Fatalf("candidates = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("candidate %d = %#v, want %#v", i, got[i], want[i])
		}
	}
}

func TestHostLabel(t *testing.T) {
	for _, tt := range []struct {
		candidate hostCandidate
		want      string
	}{
		{hostCandidate{host: `localhost`}, ``},
		{hostCandidate{host: `192.168.1.5`, iface: `eth0`, class: classWired}, ` (eth0)`},
		{hostCandidate{host: `10.0.0.7`, iface: `wlan0`, class: classWireless}, ` (wlan0)`},
		{hostCandidate{host: `100.64.0.3`, iface: `tailscale0`, class: classTunnel}, ` (tailscale0, VPN/tunnel)`},
		{hostCandidate{host: `192.168.122.1`, iface: `virbr0`, class: classVirtual}, ` (virbr0, virtual)`},
	} {
		if got := hostLabel(tt.candidate); got != tt.want {
			t.Errorf("hostLabel(%#v) = %q, want %q", tt.candidate, got, tt.want)
		}
	}
}

func TestVirtualInterface(t *testing.T) {
	for _, tt := range []struct {
		name    string
		virtual bool
	}{
		{`virbr0`, true},
		{`docker0`, true},
		{`br-1a2b3c4d5e6f`, true},
		{`veth9f3a1b`, true},
		{`vnet3`, true},
		{`vboxnet0`, true},
		{`vmnet8`, true},
		{`eth0`, false},
		{`wlan0`, false},
		{`br0`, false}, // a bridge over a physical LAN is not host-local
		{`tailscale0`, false},
	} {
		if got := virtualInterface(tt.name); got != tt.virtual {
			t.Errorf("virtualInterface(%q) = %t, want %t", tt.name, got, tt.virtual)
		}
	}
}

func TestInterfaceClass(t *testing.T) {
	// Names are chosen so the class is decided by prefix or flags, not
	// by the machine's real sysfs, keeping the test deterministic.
	for _, tt := range []struct {
		name  string
		flags net.Flags
		class hostClass
	}{
		{`wlan0`, net.FlagUp | net.FlagBroadcast, classWireless},
		{`wlp2s0`, net.FlagUp | net.FlagBroadcast, classWireless},
		{`eth0`, net.FlagUp | net.FlagBroadcast, classWired},
		{`enp3s0`, net.FlagUp | net.FlagBroadcast, classWired},
		{`tailscale0`, net.FlagUp | net.FlagPointToPoint, classTunnel},
		{`wg0`, net.FlagUp | net.FlagPointToPoint, classTunnel},
		{`tun0`, net.FlagUp, classTunnel},
		{`virbr0`, net.FlagUp | net.FlagBroadcast, classVirtual},
		{`docker0`, net.FlagUp | net.FlagBroadcast, classVirtual},
	} {
		if got := interfaceClass(tt.name, tt.flags); got != tt.class {
			t.Errorf("interfaceClass(%q, %v) = %d, want %d", tt.name, tt.flags, got, tt.class)
		}
	}
}

// flushCancelWriter cancels the request context once a streaming
// handler has flushed the wanted number of frames, which the handler
// observes as a client disconnect.
type flushCancelWriter struct {
	*httptest.ResponseRecorder
	frames int
	cancel context.CancelFunc
}

func (w *flushCancelWriter) Flush() {
	w.ResponseRecorder.Flush()
	if w.frames--; w.frames == 0 {
		w.cancel()
	}
}

// barcodeStreamFrames drives a barcode sender until it has flushed n
// frames, cancels the request as a disconnecting client would, and
// returns the codes and their width and height in modules.
func barcodeStreamFrames(t *testing.T, handler func(http.ResponseWriter, *http.Request), target string, n int) ([][]byte, image.Point) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, target, nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	handler(&flushCancelWriter{ResponseRecorder: rec, frames: n, cancel: cancel}, req)
	frames, size := splitCodes(t, rec)
	if len(frames) != n {
		t.Fatalf("%d frames, want %d", len(frames), n)
	}
	return frames, size
}

// splitCodes takes a module stream apart into its codes.
func splitCodes(t *testing.T, rec *httptest.ResponseRecorder) (codes [][]byte, size image.Point) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("stream status = %d, body %q", rec.Code, rec.Body.String())
	}
	header := rec.Header().Get(modulestream.SizeHeader)
	if _, err := fmt.Sscanf(header, `%dx%d`, &size.X, &size.Y); err != nil {
		t.Fatalf("size of the codes = %q: %v", header, err)
	}
	for body := rec.Body.Bytes(); len(body) != 0; {
		length := 1 + 3*(int(body[0])+1) + size.X*size.Y
		if len(body) < length {
			t.Fatalf("code %d is cut off", len(codes))
		}
		codes = append(codes, body[:length])
		body = body[length:]
	}
	return codes, size
}

func barcodeStreamFirstFrame(t *testing.T, handler func(http.ResponseWriter, *http.Request), target string) image.Point {
	t.Helper()
	_, size := barcodeStreamFrames(t, handler, target, 1)
	return size
}

// streamData returns content that no symbol completes, so that the
// barcode senders stream it and do not show it as one still code.
func streamData() []byte {
	data := make([]byte, 8<<10)
	rand.NewChaCha8([32]byte{1}).Read(data)
	return data
}

// A file that one symbol completes goes out as one code, and the request
// stays open while a client shows it, also after the file was streamed
// in symbols too small for it.
func TestBarcodeSendersShowASmallFileStill(t *testing.T) {
	var logged bytes.Buffer
	srv, dir := testServerWithLogging(t, log.New(&logged, ``, 0), false)
	if err := os.WriteFile(filepath.Join(dir, `f.bin`), streamData()[:200], 0o644); err != nil {
		t.Fatal(err)
	}
	// too small a symbol for it, so this streams and uses up its first parts
	barcodeStreamFrames(t, srv.jab, `/jab/f.bin?version=4&fps=60`, 2)
	for _, tt := range []struct {
		target  string
		handler func(http.ResponseWriter, *http.Request)
		size    int // of the stream's frames in modules
	}{
		{`/jab/f.bin?fps=60`, srv.jab, 97 + 4},
		{`/qr/f.bin`, srv.qr, 117 + 8},
	} {
		logged.Reset()
		ctx, cancel := context.WithTimeout(t.Context(), 700*time.Millisecond)
		defer cancel()
		rec := httptest.NewRecorder()
		tt.handler(rec, httptest.NewRequest(http.MethodGet, tt.target, nil).WithContext(ctx))
		if ctx.Err() == nil {
			t.Errorf("%s: the request ended before the client left", tt.target)
		}
		codes, size := splitCodes(t, rec)
		if len(codes) != 1 || rec.Header().Get(modulestream.StillHeader) == `` {
			t.Errorf("%s: %d codes with the headers %v, want a still one", tt.target, len(codes), rec.Header())
		}
		if size.X >= tt.size {
			t.Errorf("%s: code %d modules wide, want less than %d", tt.target, size.X, tt.size)
		}
		if tt.target[1] == 'j' && !strings.Contains(logged.String(), ` first=0 `) {
			t.Errorf("%s logged %q, want first=0", tt.target, logged.String())
		}
	}
	// what the still code showed does not count as sent
	logged.Reset()
	barcodeStreamFrames(t, srv.jab, `/jab/f.bin?version=4&fps=60`, 1)
	if strings.Contains(logged.String(), ` first=0 `) {
		t.Errorf("the stream after the still code started again: %q", logged.String())
	}
}

// TestBarcodeSendersDoNotRepeatEarly uses a file of one source block,
// whose loop at the packages' default redundancy has fewer frames than
// it takes from each sender.
func TestBarcodeSendersDoNotRepeatEarly(t *testing.T) {
	srv, dir := testServer(t)
	if err := os.WriteFile(filepath.Join(dir, `f.bin`), streamData()[:800], 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		target  string
		handler func(http.ResponseWriter, *http.Request)
		frames  int
	}{
		{`/jab/f.bin?version=4&fps=60`, srv.jab, 24},
		{`/qr/f.bin`, srv.qr, 4},
	} {
		frames, _ := barcodeStreamFrames(t, tt.handler, tt.target, tt.frames)
		for i := range frames {
			for j := range i {
				if bytes.Equal(frames[i], frames[j]) {
					t.Errorf("%s: frame %d repeats frame %d", tt.target, i, j)
				}
			}
		}
	}
}

func TestJABSenderStreamsFileAndDirectory(t *testing.T) {
	srv, dir := testServer(t)
	if err := os.WriteFile(filepath.Join(dir, `payload.bin`), streamData(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, `tree`, `nested`), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, `tree`, `nested`, `f.txt`), streamData(), 0o644); err != nil {
		t.Fatal(err)
	}

	// the default plan is fixed: version 20 is a 97-module square with a
	// 2-module margin on each side
	const wantSize = 97 + 2*2
	for _, target := range []string{`/jab/payload.bin`, `/jab/tree`} {
		if size := barcodeStreamFirstFrame(t, srv.jab, target); size != image.Pt(wantSize, wantSize) {
			t.Fatalf("%s frame = %v, want %d modules a side", target, size, wantSize)
		}
	}
}

func TestDirectSenderNavigation(t *testing.T) {
	srv, dir := testServer(t)
	if err := os.Mkdir(filepath.Join(dir, `wasm`), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, `wasm`, `f.bin`), []byte(`payload`), 0o644); err != nil {
		t.Fatal(err)
	}
	mux := srv.mux()
	for _, tc := range []struct{ target, name string }{
		{`/qr/wasm/f.bin?ecc=H&fps=3`, `f.bin`},
		{`/jab/wasm?colors=8&area=273x161&module=6&fps=10`, `wasm`},
		{`/jab/`, `this directory`},
	} {
		target := tc.target
		t.Run(target, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			req.Header.Set(`Accept`, `text/html,application/xhtml+xml,*/*;q=0.8`)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get(`Content-Type`), `text/html`) ||
				rec.Header().Get(`Vary`) != `Accept` {
				t.Fatalf("navigation got status %d and headers %v", rec.Code, rec.Header())
			}
			if !strings.Contains(rec.Body.String(), `id="directSender" data-name="`+tc.name+`"`) {
				t.Fatalf("sender label is not %q", tc.name)
			}
			if strings.HasPrefix(target, `/jab/`) && !strings.Contains(rec.Body.String(), `id="jabOptions"`) {
				t.Fatal("JAB sender settings missing")
			}
			if strings.HasPrefix(target, `/qr/`) {
				for _, control := range []string{`id="qrECC"`, `id="qrFPS"`} {
					if !strings.Contains(rec.Body.String(), control) {
						t.Fatalf("QR sender settings missing %s", control)
					}
				}
			}
			streamRequest := func(w http.ResponseWriter, r *http.Request) {
				r.Header.Set(`Accept`, `*/*`)
				mux.ServeHTTP(w, r)
			}
			barcodeStreamFirstFrame(t, streamRequest, target)
		})
	}
}

func TestQRStreamSettings(t *testing.T) {
	srv, dir := testServer(t)
	if err := os.WriteFile(filepath.Join(dir, "f.bin"), []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	mux := srv.mux()
	for _, query := range []string{"ecc=3", "fps=NaN", "fps=61"} {
		req := httptest.NewRequest(http.MethodGet, "/qr/f.bin?"+query, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s returned %d, want 400", query, rec.Code)
		}
	}
}

// The page of the root folder sends it at the senders' own paths, which
// is what a browser requests for a link to "/jab/." too.
func TestRootFolderSends(t *testing.T) {
	srv, dir := testServer(t)
	if err := os.WriteFile(filepath.Join(dir, `f.txt`), []byte(`in archive`), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	srv.page(rec, httptest.NewRequest(http.MethodGet, `/`, nil))
	for _, want := range []string{`data-transport-id="qr" data-name="this directory" href="/qr/"`, `data-transport-id="jab" data-name="this directory"`, `href="/jab/"`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("root page does not contain %q", want)
		}
	}
	mux := srv.mux()
	for _, target := range []string{`/qr/`, `/jab/`} {
		barcodeStreamFirstFrame(t, mux.ServeHTTP, target)
	}
}

func TestQRSenderStreamsDirectoryArchive(t *testing.T) {
	srv, dir := testServer(t)
	if err := os.Mkdir(filepath.Join(dir, `tree`), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, `tree`, `f.txt`), []byte(`in archive`), 0o644); err != nil {
		t.Fatal(err)
	}
	if size := barcodeStreamFirstFrame(t, srv.qr, `/qr/tree`); size.X != size.Y || size.X == 0 {
		t.Fatalf("QR archive frame = %v", size)
	}
}

func TestJABSenderMethodAndPathFailures(t *testing.T) {
	srv, dir := testServer(t)
	if err := os.Symlink(`.`, filepath.Join(dir, `linked-dir`)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	rec := httptest.NewRecorder()
	srv.jab(rec, httptest.NewRequest(http.MethodPost, `/jab/file`, nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get(`Allow`) != http.MethodGet {
		t.Fatalf("wrong-method response = %d Allow=%q", rec.Code, rec.Header().Get(`Allow`))
	}

	for _, target := range []string{`/jab/missing`, `/jab/../escape`, `/jab/linked-dir`} {
		rec := httptest.NewRecorder()
		srv.jab(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404", target, rec.Code)
		}
	}
}

func TestJABRejectsOversizedFile(t *testing.T) {
	srv, dir := testServer(t)
	f, err := os.Create(filepath.Join(dir, `large.bin`))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxBarcodeFileSize + 1); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	srv.jab(rec, httptest.NewRequest(http.MethodGet, `/jab/large.bin`, nil))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized JAB status = %d, want 413", rec.Code)
	}
}

func TestJABSenderRejectsBadSettings(t *testing.T) {
	srv, dir := testServer(t)
	if err := os.WriteFile(filepath.Join(dir, `f.bin`), streamData(), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`ecc=0`, `ecc=11`, `ecc=-1`, `ecc=3.5`, `ecc=high`, `ecc=99999999999999999999`,
		`version=0`, `version=33`, `version=-20`, `version=x`,
		`module=0`, `module=1001`, `module=-8`, `module=8px`,
		`fps=0`, `fps=-1`, `fps=0.09`, `fps=60.1`, `fps=1e-300`, `fps=1e999`, `fps=NaN`, `fps=Inf`, `fps=fast`,
		`ecc=6&version=33`,
		// each value is allowed, but the symbol cannot hold a frame
		`colors=4&version=1&ecc=10`,
		`area=239`, `area=239x`, `area=x135`, `area=0x135`, `area=-239x135`, `area=239x135x2`, `area=1e2x100`,
		`area=20x135`, `area=99999999999x21`,
		`area=239x135&version=4`,
		`single=1`, `single=1&version=4`, `area=239x135&single=2`,
		`quiet=2`, `quiet=no`, `quiet=-1`,
	} {
		rec := httptest.NewRecorder()
		srv.jab(rec, httptest.NewRequest(http.MethodGet, `/jab/f.bin?`+query, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400", query, rec.Code)
		}
	}
}

// TestJABSenderSettings checks the settings through the log lines, as
// they carry what the encoder resolved rather than what was asked, and
// the geometry through the rendered frame.
func TestJABSenderSettings(t *testing.T) {
	logLine := regexp.MustCompile(`(?m)^jab stream (start|end) t=(\d+) (stream=\d+ first=\d+ path="/jab/f\.bin" file_id=[0-9a-f]{8} bytes=8200) (.*)$`)
	var logged bytes.Buffer
	srv, dir := testServerWithLogging(t, log.New(&logged, ``, 0), false)
	if err := os.WriteFile(filepath.Join(dir, `f.bin`), streamData(), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		query    string
		size     int // side in modules, with the quiet zone's 2 per side
		settings string
	}{
		{``, 97 + 4, `colors=8 ecc=3 version=20 module=8 fps=5`},
		{`?ecc=&version=&module=&fps=`, 97 + 4, `colors=8 ecc=3 version=20 module=8 fps=5`},
		{`?ecc=10`, 97 + 4, `colors=8 ecc=10 version=20 module=8 fps=5`},
		{`?version=8`, 49 + 4, `colors=8 ecc=3 version=8 module=8 fps=5`},
		{`?module=3`, 97 + 4, `colors=8 ecc=3 version=20 module=3 fps=5`},
		{`?quiet=1`, 97 + 4, `colors=8 ecc=3 version=20 module=8 fps=5`},
		{`?quiet=0`, 97, `colors=8 ecc=3 version=20 quiet=0 module=8 fps=5`},
		{`?fps=0.5`, 97 + 4, `colors=8 ecc=3 version=20 module=8 fps=0.5`},
		{`?colors=4&ecc=6&version=12&module=16&fps=10`, 65 + 4, `colors=4 ecc=6 version=12 module=16 fps=10`},
	} {
		logged.Reset()
		before := time.Now().UnixMilli()
		size := barcodeStreamFirstFrame(t, srv.jab, `/jab/f.bin`+tt.query)
		after := time.Now().UnixMilli()
		if size != image.Pt(tt.size, tt.size) {
			t.Errorf("%q frame = %v, want %d modules a side", tt.query, size, tt.size)
		}
		lines := logLine.FindAllStringSubmatch(logged.String(), -1)
		if len(lines) != 2 || lines[0][1] != `start` || lines[1][1] != `end` {
			t.Errorf("%q logged %q, want a start and an end line", tt.query, logged.String())
			continue
		}
		start, _ := strconv.ParseInt(lines[0][2], 10, 64)
		end, _ := strconv.ParseInt(lines[1][2], 10, 64)
		if start < before || end < start || after < end {
			t.Errorf("%q logged times %d and %d, want them in order within %d to %d", tt.query, start, end, before, after)
		}
		for _, line := range lines {
			if line[3] != lines[0][3] || line[4] != tt.settings {
				t.Errorf("%q logged %q, want settings %q", tt.query, line[0], tt.settings)
			}
		}
	}
}

func TestJABSenderFillsAnArea(t *testing.T) {
	var logged bytes.Buffer
	srv, dir := testServerWithLogging(t, log.New(&logged, ``, 0), false)
	if err := os.WriteFile(filepath.Join(dir, `f.bin`), streamData(), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		query    string
		module   int
		modules  image.Point
		settings string
	}{
		{`area=102x74`, 2, image.Pt(99, 71), `area=102x74`}, // 9 symbols
		{`area=102x74&single=1`, 2, image.Pt(101, 73), `area=102x74 single=1`},
		{`area=160x74&single=1`, 2, image.Pt(145, 73), `area=160x74 single=1`},
		// an area has no more than three of the largest symbols each way
		{`area=65535x65535`, 1000, image.Pt(435, 435), `area=65535x65535`},
	} {
		logged.Reset()
		size := barcodeStreamFirstFrame(t, srv.jab, fmt.Sprintf(`/jab/f.bin?module=%d&%s`, tt.module, tt.query))
		if want := tt.modules.Add(image.Pt(4, 4)); size != want {
			t.Errorf("%s: frame = %v, want %v", tt.query, size, want)
		}
		if want := fmt.Sprintf(` colors=8 ecc=3 %s module=%d fps=5`, tt.settings, tt.module); !strings.Contains(logged.String(), want) {
			t.Errorf("%s: logged %q, want %q", tt.query, logged.String(), want)
		}
	}
}

func TestJABSenderColorSelection(t *testing.T) {
	srv, dir := testServer(t)
	if err := os.WriteFile(filepath.Join(dir, `f.bin`), streamData(), 0o644); err != nil {
		t.Fatal(err)
	}
	// values no build accepts; build-dependent modes are handled in
	// the loop below so this test cannot start an unbounded stream
	for _, target := range []string{
		`/jab/f.bin?colors=7`,
		`/jab/f.bin?colors=abc`,
		`/jab/f.bin?colors=512`,
		`/jab/f.bin?colors=-8`,
	} {
		rec := httptest.NewRecorder()
		srv.jab(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400", target, rec.Code)
		}
	}
	// one accepted value proves the parameter reaches the encoder;
	// per-mode encode and decode behavior belongs to the libraries.
	// 4 colors keeps the frame cheap and the geometry fixed.
	const wantSize = 97 + 2*2
	if size := barcodeStreamFirstFrame(t, srv.jab, `/jab/f.bin?colors=4`); size != image.Pt(wantSize, wantSize) {
		t.Errorf("4 colors frame = %v, want %d modules a side", size, wantSize)
	}
	for _, colors := range []int{16, 32, 64, 128, 256} {
		if slices.Contains(jabstream.SupportedColors(), colors) {
			continue
		}
		rec := httptest.NewRecorder()
		srv.jab(rec, httptest.NewRequest(http.MethodGet, `/jab/f.bin?colors=`+strconv.Itoa(colors), nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("unsupported %d colors status = %d, want 400", colors, rec.Code)
		}
	}
}
