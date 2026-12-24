//go:build !(js && wasm)

package modulestream

import (
	"fmt"
	"image"
	"net/http"
)

const (
	// SizeHeader names the width and the height of a stream's codes in
	// modules, as in 101x101.
	SizeHeader = `Code-Size`
	// StillHeader is set on a stream whose one code does not change.
	StillHeader = `Code-Still`
)

// Writer sends the codes of one stream as a response. The first code sets
// the size of all.
type Writer struct {
	to    http.ResponseWriter
	still bool
	size  image.Point
	buf   []byte
}

// NewWriter returns a Writer for a stream, or for one still code.
func NewWriter(to http.ResponseWriter, still bool) *Writer {
	return &Writer{to: to, still: still}
}

// Write sends one code and flushes it, so that the page can draw it at
// once.
func (w *Writer) Write(code *image.Paletted) error {
	size := code.Rect.Size()
	if w.size == (image.Point{}) {
		w.size = size
		header := w.to.Header()
		header.Set(`Content-Type`, `application/octet-stream`)
		header.Set(`Cache-Control`, `no-store`)
		header.Set(SizeHeader, fmt.Sprintf(`%dx%d`, size.X, size.Y))
		if w.still {
			header.Set(StillHeader, `1`)
		}
		w.to.WriteHeader(http.StatusOK)
	}
	if size != w.size {
		return fmt.Errorf(`modulestream: a code of %v modules in a stream of %v`, size, w.size)
	}
	var err error
	if w.buf, err = Append(w.buf[:0], code); err != nil {
		return err
	}
	if _, err := w.to.Write(w.buf); err != nil {
		return err
	}
	if f, ok := w.to.(http.Flusher); ok {
		f.Flush()
	}
	return nil
}
