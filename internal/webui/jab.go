package webui

import (
	"context"
	"fmt"
	"image"
	"log"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/srlehn/serve/jabstream"
)

// JABWatch is shown the codes of one stream as they go out.
type JABWatch interface {
	// Sent has the arguments of jabstream.Sender.Sent.
	Sent(part uint64, parts []int, at time.Time)
	Close()
}

// JABStreams sends JAB streams to the pages that draw them, and logs each.
type JABStreams struct {
	Logger *log.Logger
	// Watch, if set, is called for each stream before its first code. A
	// steered stream leaves its rate to the watcher.
	Watch func(id int64, path string, st *jabstream.Stream, sender *jabstream.Sender, steered bool) JABWatch

	count atomic.Int64
	parts partMemory
}

// Number returns the number of the next stream.
func (s *JABStreams) Number() int64 { return s.count.Add(1) }

// Send sends the stream that Number numbered, going on after the parts of its
// file that went out before, and logs it under path.
func (s *JABStreams) Send(w http.ResponseWriter, req *http.Request, id int64, path string, st *jabstream.Stream, steered bool) {
	sender := &jabstream.Sender{Stream: st}
	if !st.Still() {
		sender.First = s.parts.first(st.FileID())
	}
	var watch JABWatch
	if s.Watch != nil {
		watch = s.Watch(id, path, st, sender, steered)
		defer watch.Close()
	}
	sender.Sent = func(part uint64, parts []int, at time.Time) {
		next := part
		for _, n := range parts {
			next += uint64(n)
		}
		// a still code has the first parts, whatever went out before it
		if !st.Still() {
			s.parts.sent(st.FileID(), next)
		}
		if watch != nil {
			watch.Sent(part, parts, at)
		}
	}
	defer s.log(id, sender.First, path, st)()
	sender.ServeHTTP(w, req)
}

// Follow logs the stream that Number numbered and that a page encodes itself,
// from now until ctx is done. What the page showed is not known here, so a
// watcher learns of no code.
func (s *JABStreams) Follow(ctx context.Context, id int64, path string, st *jabstream.Stream) {
	if s.Watch != nil {
		defer s.Watch(id, path, st, &jabstream.Sender{Stream: st}, false).Close()
	}
	defer s.log(id, 0, path, st)()
	<-ctx.Done()
}

// log logs the start of a stream and returns what logs its end.
func (s *JABStreams) log(id int64, first uint64, path string, st *jabstream.Stream) (end func()) {
	used := st.Options()
	geometry := fmt.Sprintf(`version=%d`, used.Plan.Version)
	if area := used.Plan.Area; area != (image.Point{}) {
		geometry = fmt.Sprintf(`area=%dx%d`, area.X, area.Y)
	}
	if used.Plan.Single {
		geometry += ` single=1`
	}
	if st.Still() {
		geometry += ` still=1`
	}
	if used.Plan.QuietZone {
		geometry += ` quiet=1`
	}
	if used.NoEarlyName {
		geometry += ` name=0`
	}
	stream := fmt.Sprintf("stream=%d first=%d path=%q file_id=%08x bytes=%d colors=%d ecc=%d %s module=%d fps=%g",
		id, first, path, st.FileID(), st.MessageBytes(), used.Plan.Colors, used.Plan.ECC, geometry, used.ModulePx, used.FPS)
	s.Logger.Printf(`jab stream start t=%d %s`, time.Now().UnixMilli(), stream)
	return func() { s.Logger.Printf(`jab stream end t=%d %s`, time.Now().UnixMilli(), stream) }
}

// JABDefaultFPS returns the default rates by the layout of a code, "docked" or
// "single", and by its color count, for the sender of the page.
func JABDefaultFPS() map[string]map[int]float64 {
	return map[string]map[int]float64{`docked`: jabstream.DefaultFPS(true), `single`: jabstream.DefaultFPS(false)}
}
