//go:build !(js && wasm)

// Kept out of wasm builds for the same reason as qrstream's sender: a
// live stream over HTTP is meaningless inside a browser worker.

package jabstream

import (
	"errors"
	"math"
	"net/http"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/srlehn/serve/internal/modulestream"
)

// ServeHTTP streams the frame loop until the client disconnects, in the
// form of internal/modulestream: the modules of each code and their colors,
// which the client draws. It is a Sender with the stream's own settings.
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
// encoded ahead on several goroutines, see Stream.Codes, and sent in
// loop order at the current rate; when encoding cannot keep up, each
// frame goes out as soon as it is ready. A still code is all there is to
// send, and the request stays open while the client shows it.
func (s *Sender) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	out := modulestream.NewWriter(w, s.Stream.still)
	wait := time.NewTimer(0)
	defer wait.Stop()
	var next time.Time
	for code, err := range s.Stream.Codes(ctx, s.First, encoders()) {
		if err != nil {
			return
		}
		if err := out.Write(code.Modules); err != nil {
			return
		}
		now := time.Now()
		if s.Sent != nil {
			s.Sent(code.Part, code.Parts, now)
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

// encoders is the number of frames encoded at once. One goroutine falls
// behind where encoding a large code outlasts the display interval, and
// a quarter of the cores leaves the computer to its user, whatever the rate.
func encoders() int {
	return max(1, runtime.GOMAXPROCS(0)/4)
}
