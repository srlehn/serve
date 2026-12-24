package jabstream

import (
	"context"
	"image"
	"iter"
)

// Code is one code of a stream's loop.
type Code struct {
	// Part is the index of the code's first part, and Parts counts those
	// of each of its symbols, which follow one another. The part after the
	// last is where another plan of the stream goes on.
	Part  uint64
	Parts []int
	// Modules is the code as Stream.Modules returns it.
	Modules *image.Paletted
}

// Codes yields the codes of the loop from the part first, modulo the loop's
// parts, again and again until ctx ends or the caller breaks off. A still
// stream has only its one code, so there the sequence ends after it.
//
// The codes are encoded ahead on so many goroutines, at least one, since a
// large code can take longer than it is shown. They keep that many codes
// ready, and end with the code they are at once the sequence is over. A code
// that cannot be encoded comes with an error and without its modules, and the
// sequence goes on.
//
// An app that calls from threads of its own, as through cgo, must not take the
// codes one by one with iter.Pull2: Go ends the program when another thread
// than the first one goes on. A goroutine that passes them on through a channel
// is safe.
func (s *Stream) Codes(ctx context.Context, first uint64, parallel int) iter.Seq2[Code, error] {
	return func(yield func(Code, error) bool) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		for pending := range s.encodeAhead(ctx, first, max(1, parallel)) {
			var code encodedCode
			select {
			case code = <-pending:
			case <-ctx.Done():
				return
			}
			// a select picks at random among ready cases, so a code can
			// be ready after the end
			if ctx.Err() != nil || !yield(code.Code, code.err) {
				return
			}
		}
	}
}

type encodedCode struct {
	Code
	err error
}

type encodeJob struct {
	codeFrame
	done chan<- encodedCode
}

// encodeAhead yields one channel per code in loop order, each receiving that
// code once it is encoded.
func (s *Stream) encodeAhead(ctx context.Context, first uint64, parallel int) <-chan chan encodedCode {
	order := make(chan chan encodedCode, parallel)
	jobs := make(chan encodeJob)
	for range parallel {
		go func() {
			for job := range jobs {
				code := encodedCode{Code: Code{Part: job.part, Parts: job.parts}, err: ctx.Err()}
				if code.err == nil {
					code.Modules, code.err = s.Modules(job.sealed)
				}
				job.done <- code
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
				done := make(chan encodedCode, 1)
				// queue the result slot first: it bounds the lookahead
				// before the frame is handed to a goroutine
				select {
				case order <- done:
				case <-ctx.Done():
					return
				}
				select {
				case jobs <- encodeJob{frame, done}:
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
