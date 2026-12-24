//go:build serve_debug

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

const (
	// maxStoredFramePixels bounds one camera frame posted to the
	// frame store, mirroring the wasm shim's allocation bound.
	maxStoredFramePixels = 4096 * 4096
	frameStorePath       = `/framestore`
)

// frameStore writes camera frames posted by the scanner page to
// disk: one lossless PNG per frame named prefix<start>-<n>.png plus
// one JSON metadata line each in prefixframes.jsonl. The per-process
// start stamp keeps repeated runs with the same prefix from
// overwriting each other. It exists for field debugging: a failing
// scan leaves the exact decoder input behind as replayable fixtures.
type frameStore struct {
	prefix string
	start  string
	mu     sync.Mutex
	n      int
}

func newFrameStore(prefix string) *frameStore {
	return &frameStore{prefix: prefix, start: time.Now().Format(`20060102-150405`)}
}

// frameMeta is the metadata stored with each frame: the page reports
// capture geometry, the server adds provenance. The file name is
// relative to the metadata log's own directory.
type frameMeta struct {
	File string `json:"file"`
	Time string `json:"time"`
	// Seq numbers every page-side capture, stored or skipped, so
	// gaps in the stored sequence are visible; Dropped is the
	// running count of frames the page skipped under upload
	// backpressure.
	Seq     int64 `json:"seq,omitempty"`
	Dropped int64 `json:"dropped,omitempty"`
	// FileID ties a frame to its transfer: the stream fileID as 8
	// lowercase hex digits, sent by a receiver that has read it.
	FileID string `json:"file_id,omitempty"`
	// Step and Frame are a hands-free run's step and the frame's number
	// in the decoder's records.
	Step        int64   `json:"step,omitempty"`
	Frame       int64   `json:"frame,omitempty"`
	Width       int     `json:"width"`
	Height      int     `json:"height"`
	VideoWidth  int     `json:"video_width,omitempty"`
	VideoHeight int     `json:"video_height,omitempty"`
	Zoom        float64 `json:"zoom,omitempty"`
	CropZoom    float64 `json:"crop_zoom,omitempty"`
	Backend     string  `json:"backend,omitempty"`
	PageTimeMS  int64   `json:"page_time_ms,omitempty"`
	UserAgent   string  `json:"user_agent,omitempty"`
	RemoteAddr  string  `json:"remote_addr,omitempty"`
}

func (st *frameStore) store(img *image.NRGBA, meta frameMeta) (string, error) {
	var buf bytes.Buffer
	// BestSpeed: the store keeps up with a scan session; PNG stays
	// lossless at every compression level.
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, img); err != nil {
		return ``, err
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	// only now, so that a session without frames leaves no empty directory
	if err := os.MkdirAll(filepath.Dir(st.prefix+`frames.jsonl`), 0o755); err != nil {
		return ``, err
	}
	st.n++
	name := fmt.Sprintf(`%s%s-%04d.png`, st.prefix, st.start, st.n)
	if err := os.WriteFile(name, buf.Bytes(), 0o644); err != nil {
		return ``, err
	}
	meta.File = filepath.Base(name)
	line, err := json.Marshal(meta)
	if err != nil {
		return ``, err
	}
	f, err := os.OpenFile(st.prefix+`frames.jsonl`, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return ``, err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		f.Close()
		return ``, err
	}
	return name, f.Close()
}

// storeFrame receives one camera frame from the scanner page as raw
// RGBA bytes (the exact ImageData the decoder worker gets) and hands
// it to the frame store. Registered only when --store-frames is set.
func (s *server) storeFrame(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if !sameOrigin(req) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	query := req.URL.Query()
	width, _ := strconv.Atoi(query.Get(`w`))
	height, _ := strconv.Atoi(query.Get(`h`))
	if width <= 0 || height <= 0 || width > maxStoredFramePixels/height {
		s.requestError(w, req, http.StatusBadRequest,
			fmt.Sprintf(`bad frame dimensions %dx%d`, width, height), nil)
		return
	}
	fileID := query.Get(`file_id`)
	if fileID != `` && !validFileID(fileID) {
		s.requestError(w, req, http.StatusBadRequest,
			fmt.Sprintf(`bad file_id %q, want 8 lowercase hex digits`, fileID), nil)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, 4*maxStoredFramePixels))
	if err != nil {
		status := http.StatusBadRequest
		message := `could not read the frame`
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			status = http.StatusRequestEntityTooLarge
			message = `frame is too large`
		}
		s.requestError(w, req, status, message, err)
		return
	}
	if len(body) != 4*width*height {
		s.requestError(w, req, http.StatusBadRequest,
			fmt.Sprintf(`frame has %d bytes, dimensions %dx%d need %d`, len(body), width, height, 4*width*height), nil)
		return
	}
	img := &image.NRGBA{Pix: body, Stride: 4 * width, Rect: image.Rect(0, 0, width, height)}
	videoWidth, _ := strconv.Atoi(query.Get(`vw`))
	videoHeight, _ := strconv.Atoi(query.Get(`vh`))
	zoom, _ := strconv.ParseFloat(query.Get(`zoom`), 64)
	cropZoom, _ := strconv.ParseFloat(query.Get(`crop`), 64)
	pageTime, _ := strconv.ParseInt(query.Get(`t`), 10, 64)
	seq, _ := strconv.ParseInt(query.Get(`seq`), 10, 64)
	dropped, _ := strconv.ParseInt(query.Get(`dropped`), 10, 64)
	step, _ := strconv.ParseInt(query.Get(`step`), 10, 64)
	frame, _ := strconv.ParseInt(query.Get(`frame`), 10, 64)
	name, err := s.frameStore.store(img, frameMeta{
		Time:        time.Now().Format(time.RFC3339Nano),
		Seq:         seq,
		Dropped:     dropped,
		FileID:      fileID,
		Step:        step,
		Frame:       frame,
		Width:       width,
		Height:      height,
		VideoWidth:  videoWidth,
		VideoHeight: videoHeight,
		Zoom:        zoom,
		CropZoom:    cropZoom,
		Backend:     query.Get(`backend`),
		PageTimeMS:  pageTime,
		UserAgent:   req.UserAgent(),
		RemoteAddr:  req.RemoteAddr,
	})
	if err != nil {
		s.requestError(w, req, http.StatusInternalServerError, `could not store the frame`, err)
		return
	}
	s.logger.Printf(`stored frame %s seq=%d dropped=%d`, name, seq, dropped)
	w.WriteHeader(http.StatusNoContent)
}

// validFileID reports whether s is a stream fileID written as serve
// writes it: exactly 8 lowercase hex digits.
func validFileID(s string) bool {
	if len(s) != 8 {
		return false
	}
	for _, c := range []byte(s) {
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}
