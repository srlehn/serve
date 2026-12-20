//go:build !(js && wasm)

// Kept out of wasm builds for the same reason as qrstream's sender:
// the live multipart stream is meaningless inside a browser worker.

package jabstream

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"math"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"runtime"
	"strconv"
	"sync/atomic"
	"time"
)

// ServeHTTP streams the frame loop as a multipart/x-mixed-replace
// motion stream with lossless PNG frames (sharp module edges and
// exact palette colors, which JAB decoding depends on far more than
// monochrome QR does), until the client disconnects. It is a Sender
// with the stream's own settings.
func (s *Stream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	(&Sender{Stream: s}).ServeHTTP(w, r)
}

// Sender sends one viewer's motion stream of a Stream. Beyond
// Stream.ServeHTTP it can start anywhere in the loop, report each
// symbol it sends, and change its rate while it runs, so that a
// server can go on where an earlier stream of the file stopped, for
// this or another symbol plan, and steer the rate from what a receiver
// reads.
type Sender struct {
	Stream *Stream
	// First is the index of the first part sent, modulo the loop's
	// parts.
	First uint64
	// MaxFPS sizes the rendering for the highest rate SetFPS will
	// set; below the stream's own rate it has no effect.
	MaxFPS float64
	// Sent, if set, is called after each frame is written and
	// flushed, with the index of its first part and the part count of
	// each of its symbols, whose parts follow one another.
	Sent func(part uint64, parts []int, at time.Time)

	fps atomic.Uint64 // math.Float64bits; zero is the stream's rate
}

// SetFPS changes the rate of a running or future stream. It is safe
// to call while ServeHTTP runs.
func (s *Sender) SetFPS(fps float64) error {
	if !(fps > 0) || math.IsInf(fps, 0) {
		return errors.New(`jabstream: frame rate must be positive and finite`)
	}
	s.fps.Store(math.Float64bits(fps))
	return nil
}

// FPS returns the current rate.
func (s *Sender) FPS() float64 {
	if bits := s.fps.Load(); bits != 0 {
		return math.Float64frombits(bits)
	}
	return s.Stream.opt.FPS
}

// ServeHTTP streams frames until the client disconnects. Frames are
// rendered ahead on several goroutines, see renderAhead, and sent in
// loop order at the current rate; when rendering cannot keep up, each
// frame goes out as soon as it is ready. A still code is all there is to
// send, and the request stays open while the client shows it.
func (s *Sender) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	mw := multipart.NewWriter(w)
	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary="+mw.Boundary())
	w.WriteHeader(http.StatusOK)
	wait := time.NewTimer(0)
	defer wait.Stop()
	var next time.Time
	for pending := range s.Stream.renderAhead(ctx, s.First, s.parallelism()) {
		var frame renderedFrame
		select {
		case frame = <-pending:
		case <-ctx.Done():
			return
		}
		// a select picks at random among ready cases, so a frame can be
		// ready after the client is gone
		if frame.err != nil || ctx.Err() != nil {
			return
		}
		// a part is only terminated by the *next* boundary (RFC
		// 2046), which here arrives a full interval later; the
		// per-part Content-Length lets the browser display each
		// frame completely the moment its bytes are in
		copies := 1
		if s.Stream.still {
			// Chromium shows a frame when the next one starts, so
			// the only one is sent again
			copies = 2
		}
		for range copies {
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
		}
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		now := time.Now()
		if s.Sent != nil {
			s.Sent(frame.part, frame.parts, now)
		}
		if s.Stream.still {
			<-ctx.Done()
			return
		}
		// the next frame is due one interval of the current rate
		// after this one was due; a stream that fell behind does not
		// burst to catch up
		if next.IsZero() {
			next = now
		}
		next = next.Add(time.Duration(float64(time.Second) / s.FPS()))
		if next.Before(now) {
			next = now
		}
		wait.Reset(next.Sub(now))
		select {
		case <-wait.C:
		case <-ctx.Done():
			return
		}
	}
}

// parallelism is the number of frames rendered at once. Encoding a
// large symbol outlasts the display interval at higher rates, so a
// single goroutine falls behind. A second's worth of frames in flight
// at the highest rate keeps up with render times up to a second, and
// bounds the work lost when a viewer closes the stream to that second.
func (s *Sender) parallelism() int {
	fps := max(s.MaxFPS, s.FPS())
	return min(runtime.GOMAXPROCS(0), max(2, int(math.Ceil(fps))))
}

type renderedFrame struct {
	part  uint64
	parts []int
	png   []byte
	err   error
}

type renderJob struct {
	codeFrame
	done chan<- renderedFrame
}

// renderAhead renders the frame loop from the part first, repeated
// until ctx ends, on parallel goroutines. It yields one channel per
// frame in loop order, each receiving that frame once it is rendered,
// and runs at most parallel frames ahead of the reader.
func (s *Stream) renderAhead(ctx context.Context, first uint64, parallel int) <-chan chan renderedFrame {
	order := make(chan chan renderedFrame, parallel)
	jobs := make(chan renderJob)
	for range parallel {
		go func() {
			var buf bytes.Buffer
			for job := range jobs {
				frame := s.renderPNG(ctx, job.sealed, &buf)
				frame.part, frame.parts = job.part, job.parts
				job.done <- frame
			}
		}()
	}
	go func() {
		defer close(order)
		defer close(jobs)
		if s.NumFrames() == 0 {
			return
		}
		for {
			for frame := range s.frames(first) {
				done := make(chan renderedFrame, 1)
				// queue the result slot first: it bounds the lookahead
				// before the frame is handed to a worker
				select {
				case order <- done:
				case <-ctx.Done():
					return
				}
				select {
				case jobs <- renderJob{frame, done}:
				case <-ctx.Done():
					return
				}
			}
			if s.still {
				return
			}
		}
	}()
	return order
}

func (s *Stream) renderPNG(ctx context.Context, sealed []byte, buf *bytes.Buffer) renderedFrame {
	if err := ctx.Err(); err != nil {
		return renderedFrame{err: err}
	}
	img, err := s.Render(sealed)
	if err != nil {
		return renderedFrame{err: err}
	}
	buf.Reset()
	if err := png.Encode(buf, img); err != nil {
		return renderedFrame{err: err}
	}
	return renderedFrame{png: bytes.Clone(buf.Bytes())}
}
