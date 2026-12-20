//go:build !(js && wasm)

// Kept out of wasm builds: the live multipart stream is meaningless
// inside a browser, and excluding it keeps net/http (which TinyGo's
// js port cannot compile) out of the wasm decoder.

package qrstream

import (
	"bytes"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"time"
)

// ServeHTTP streams the frame loop as a multipart/x-mixed-replace
// motion stream (MJPEG-style, but with lossless PNG frames: sharp
// module edges, no JPEG ringing), which browsers render as a live
// video, until the client disconnects. A still code is all there is to
// send, and the request stays open while the client shows it.
func (s *Stream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	mw := multipart.NewWriter(w)
	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary="+mw.Boundary())
	w.WriteHeader(http.StatusOK)
	interval := time.Duration(float64(time.Second) / s.opt.FPS)
	tick := time.NewTicker(interval)
	defer tick.Stop()
	var buf bytes.Buffer
	for {
		for img, err := range s.Frames() {
			if err != nil {
				return
			}
			// a part is only terminated by the *next* boundary (RFC
			// 2046), which here arrives a full interval later; the
			// per-part Content-Length lets the browser display each
			// frame completely the moment its bytes are in
			buf.Reset()
			if err := png.Encode(&buf, img); err != nil {
				return
			}
			copies := 1
			if s.still {
				// Chromium shows a frame when the next one starts, so
				// the only one is sent again
				copies = 2
			}
			for range copies {
				part, err := mw.CreatePart(textproto.MIMEHeader{
					"Content-Type":   {"image/png"},
					"Content-Length": {strconv.Itoa(buf.Len())},
				})
				if err != nil {
					return
				}
				if _, err := part.Write(buf.Bytes()); err != nil {
					return
				}
			}
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			if s.still {
				<-r.Context().Done()
				return
			}
			select {
			case <-tick.C:
			case <-r.Context().Done():
				return
			}
		}
	}
}
