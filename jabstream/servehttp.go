//go:build !(js && wasm)

// Kept out of wasm builds for the same reason as qrstream's sender:
// the live multipart stream is meaningless inside a browser worker.

package jabstream

import (
	"bytes"
	"context"
	"image/png"
	"math"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"runtime"
	"strconv"
	"time"
)

// ServeHTTP streams the frame loop as a multipart/x-mixed-replace
// motion stream with lossless PNG frames (sharp module edges and
// exact palette colors, which JAB decoding depends on far more than
// monochrome QR does), until the client disconnects. Frames are
// rendered ahead on several goroutines, see renderAhead, and sent in
// loop order once per tick; when rendering cannot keep up, each frame
// goes out as soon as it is ready.
func (s *Stream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	mw := multipart.NewWriter(w)
	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary="+mw.Boundary())
	w.WriteHeader(http.StatusOK)
	interval := time.Duration(float64(time.Second) / s.opt.FPS)
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for pending := range s.renderAhead(ctx, s.parallelism()) {
		var frame renderedFrame
		select {
		case frame = <-pending:
		case <-ctx.Done():
			return
		}
		if frame.err != nil {
			return
		}
		// a part is only terminated by the *next* boundary (RFC
		// 2046), which here arrives a full interval later; the
		// per-part Content-Length lets the browser display each
		// frame completely the moment its bytes are in
		part, err := mw.CreatePart(textproto.MIMEHeader{
			"Content-Type":   {"image/png"},
			"Content-Length": {strconv.Itoa(len(frame.png))},
		})
		if err != nil {
			return
		}
		if _, err := part.Write(frame.png); err != nil {
			return
		}
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return
		}
	}
}

// parallelism is the number of frames rendered at once. Encoding a
// large symbol outlasts the display interval at higher rates, so a
// single goroutine falls behind. A second's worth of frames in flight
// keeps up with render times up to a second, and bounds the work lost
// when a viewer closes the stream to that second.
func (s *Stream) parallelism() int {
	return min(runtime.GOMAXPROCS(0), max(2, int(math.Ceil(s.opt.FPS))))
}

type renderedFrame struct {
	png []byte
	err error
}

type renderJob struct {
	sealed []byte
	done   chan<- renderedFrame
}

// renderAhead renders the frame loop, repeated until ctx ends, on
// parallel goroutines. It yields one channel per frame in loop order,
// each receiving that frame once it is rendered, and runs at most
// parallel frames ahead of the reader.
func (s *Stream) renderAhead(ctx context.Context, parallel int) <-chan chan renderedFrame {
	order := make(chan chan renderedFrame, parallel)
	jobs := make(chan renderJob)
	for range parallel {
		go func() {
			var buf bytes.Buffer
			for job := range jobs {
				job.done <- s.renderPNG(ctx, job.sealed, &buf)
			}
		}()
	}
	go func() {
		defer close(order)
		defer close(jobs)
		for {
			for sealed := range s.FrameBytes() {
				done := make(chan renderedFrame, 1)
				// queue the result slot first: it bounds the lookahead
				// before the frame is handed to a worker
				select {
				case order <- done:
				case <-ctx.Done():
					return
				}
				select {
				case jobs <- renderJob{sealed, done}:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return order
}

func (s *Stream) renderPNG(ctx context.Context, sealed []byte, buf *bytes.Buffer) renderedFrame {
	if err := ctx.Err(); err != nil {
		return renderedFrame{err: err}
	}
	img, err := s.render(sealed)
	if err != nil {
		return renderedFrame{err: err}
	}
	buf.Reset()
	if err := png.Encode(buf, img); err != nil {
		return renderedFrame{err: err}
	}
	return renderedFrame{png: bytes.Clone(buf.Bytes())}
}
