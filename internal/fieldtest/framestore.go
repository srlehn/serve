package fieldtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/srlehn/serve/internal/webui"
)

const (
	// maxStoredFramePixels bounds one camera frame posted to the
	// frame store, mirroring the wasm shim's allocation bound.
	maxStoredFramePixels = 4096 * 4096
	FramesPath           = `/framestore`
	// depthKind marks a picture of distances in place of colors, from a phone
	// that measures them. It has the Seq of the camera's picture of the same
	// moment.
	depthKind = `depth`
)

// FrameStore writes camera frames posted by the scanner page to
// disk: one lossless PNG per frame named prefix<start>-<n>.png plus
// one JSON metadata line each in prefixframes.jsonl. The per-process
// start stamp keeps repeated runs with the same prefix from
// overwriting each other. It exists for field debugging: a failing
// scan leaves the exact decoder input behind as replayable fixtures.
type FrameStore struct {
	logger *log.Logger
	runs   *Diag // nil without test runs
	prefix string
	start  string
	mu     sync.Mutex
	n      int
}

// NewFrameStore returns a store of frames whose files begin with prefix. runs
// knows the codes of the test runs, or is nil if there are none.
func NewFrameStore(prefix string, runs *Diag, logger *log.Logger) *FrameStore {
	return &FrameStore{logger: logger, runs: runs, prefix: prefix, start: time.Now().Format(`20060102-150405`)}
}

// frameMeta is the metadata stored with each frame: the page reports
// capture geometry, the server adds provenance. The file name is
// relative to the metadata log's own directory.
type frameMeta struct {
	File string `json:"file"`
	Kind string `json:"kind,omitempty"` // depthKind, or nothing for the camera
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
	// Step and Frame are a test run's step and the frame's number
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
	Browser     string  `json:"browser"`
	USB         bool    `json:"usb"` // whether it came over the cable
}

// Register adds the address that takes the frames.
func (st *FrameStore) Register(mux *http.ServeMux) {
	mux.HandleFunc(FramesPath, st.storeFrame)
}

func (st *FrameStore) store(img image.Image, meta frameMeta) (string, error) {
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
	name := fmt.Sprintf(`%s%s-%04d`, st.prefix, st.start, st.n)
	if meta.Kind != `` {
		name += `-` + meta.Kind
	}
	name += `.png`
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
// RGBA bytes (the exact ImageData the decoder worker gets) and
// stores it. A picture of depthKind has 16 bits for each pixel, the low
// byte first: millimeters, or 0 where nothing was measured.
func (st *FrameStore) storeFrame(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		webui.MethodNotAllowed(w, http.MethodPost)
		return
	}
	if !webui.SameOrigin(req) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	query := req.URL.Query()
	width, _ := strconv.Atoi(query.Get(`w`))
	height, _ := strconv.Atoi(query.Get(`h`))
	if width <= 0 || height <= 0 || width > maxStoredFramePixels/height {
		webui.RequestError(st.logger, w, req, http.StatusBadRequest,
			fmt.Sprintf(`bad frame dimensions %dx%d`, width, height), nil)
		return
	}
	kind, pixel := query.Get(`kind`), 4
	switch kind {
	case ``:
	case depthKind:
		pixel = 2
	default:
		webui.RequestError(st.logger, w, req, http.StatusBadRequest, fmt.Sprintf(`unknown kind %q of a frame`, kind), nil)
		return
	}
	fileID := query.Get(`file_id`)
	if fileID != `` && !validFileID(fileID) {
		webui.RequestError(st.logger, w, req, http.StatusBadRequest,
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
		webui.RequestError(st.logger, w, req, status, message, err)
		return
	}
	if len(body) != pixel*width*height {
		webui.RequestError(st.logger, w, req, http.StatusBadRequest,
			fmt.Sprintf(`frame has %d bytes, dimensions %dx%d need %d`, len(body), width, height, pixel*width*height), nil)
		return
	}
	pageTime, _ := strconv.ParseInt(query.Get(`t`), 10, 64)
	step, _ := strconv.ParseInt(query.Get(`step`), 10, 64)
	// In a run the camera can see the code of anybody around. Of a picture from
	// before serve was started only the phone knows what the run had shown.
	if st.runs != nil && pageTime >= st.runs.start.UnixMilli() && st.runs.strange(step, fileID) {
		webui.RequestError(st.logger, w, req, http.StatusConflict, `the picture is of a code that no test run has shown`, errors.New(`a picture of a strange code`))
		return
	}
	var img image.Image = &image.NRGBA{Pix: body, Stride: 4 * width, Rect: image.Rect(0, 0, width, height)}
	if kind == depthKind {
		for i := 0; i < len(body); i += 2 {
			body[i], body[i+1] = body[i+1], body[i]
		}
		img = &image.Gray16{Pix: body, Stride: 2 * width, Rect: image.Rect(0, 0, width, height)}
	}
	videoWidth, _ := strconv.Atoi(query.Get(`vw`))
	videoHeight, _ := strconv.Atoi(query.Get(`vh`))
	zoom, _ := strconv.ParseFloat(query.Get(`zoom`), 64)
	cropZoom, _ := strconv.ParseFloat(query.Get(`crop`), 64)
	seq, _ := strconv.ParseInt(query.Get(`seq`), 10, 64)
	dropped, _ := strconv.ParseInt(query.Get(`dropped`), 10, 64)
	frame, _ := strconv.ParseInt(query.Get(`frame`), 10, 64)
	name, err := st.store(img, frameMeta{
		Kind:        kind,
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
		Browser:     browserName(req.UserAgent()),
		USB:         req.RemoteAddr == `usb`,
	})
	if err != nil {
		webui.RequestError(st.logger, w, req, http.StatusInternalServerError, `could not store the frame`, err)
		return
	}
	st.logger.Printf(`stored frame %s seq=%d dropped=%d`, name, seq, dropped)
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
