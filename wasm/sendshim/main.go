//go:build js && wasm

// Browser-side QR/JAB sender. The worker requests one frame at a time;
// no frame cache or HTTP server is needed. A JAB stream changes its
// symbol plan without a new start: it goes on with the parts after the
// last ones sent, so a receiver keeps its progress and gets new parts.
package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io/fs"
	"iter"
	"math"
	"syscall/js"
	"testing/fstest"
	"time"

	"github.com/srlehn/serve/internal/modulestream"
	"github.com/srlehn/serve/internal/payload"
	"github.com/srlehn/serve/internal/runfile"
	"github.com/srlehn/serve/jabstream"
	"github.com/srlehn/serve/qrstream"
	"github.com/srlehn/serve/unixarchive"
)

// next draws the next frame of the stream being sent, or returns nil
// while the still code it drew last stays.
var next func() (*image.Paletted, error)

// still tells whether the frame drawn last is a still code.
var still func() bool

// the JAB stream being sent, nil for QR, and its next part
var jab *jabstream.Stream
var part uint64

// drawn is the still JAB code on screen, if any.
var drawn *jabstream.Stream

func nextJAB() (*image.Paletted, error) {
	if jab == drawn {
		return nil, nil
	}
	for first, sealed := range jab.FrameBytesFrom(part) {
		if jab.Still() {
			drawn = jab
		} else {
			part = first + uint64(jab.PartsPerFrame())
		}
		return jab.Modules(sealed)
	}
	return nil, errors.New("empty stream")
}

// nextQR goes round the stream's loop, or draws its still code once.
func nextQR(s *qrstream.Stream) func() (*image.Paletted, error) {
	pull, _ := iter.Pull2(func(yield func(*image.Paletted, error) bool) {
		for {
			for im, err := range s.Frames() {
				if !yield(im, err) {
					return
				}
			}
			for s.Still() {
				if !yield(nil, nil) {
					return
				}
			}
		}
	})
	return func() (*image.Paletted, error) {
		im, err, _ := pull()
		return im, err
	}
}

// plan reads the symbol plan out of the worker's message.
func plan(settings js.Value) jabstream.Plan {
	p := jabstream.Plan{Colors: settings.Get("colors").Int(), ECC: settings.Get("ecc").Int(), Single: settings.Get("single").Truthy(), QuietZone: settings.Get("quietZone").Truthy()}
	if area := settings.Get("area"); area.Truthy() {
		p.Area = image.Pt(area.Index(0).Int(), area.Index(1).Int())
	} else if version := settings.Get("version"); version.Truthy() {
		p.Version = version.Int()
	}
	return p
}

// content returns the bytes of one of the message's files.
func content(file js.Value) []byte {
	from := js.Global().Get("Uint8Array").New(file.Get("buffer"))
	data := make([]byte, from.Length())
	js.CopyBytesToGo(data, from)
	return data
}

// pack returns the archive that serve makes of a folder with these files. A
// page learns no times of folders. They get that of the newest file, so that
// the archive stays the same when a stream of it starts again.
func pack(name string, files js.Value) (string, []byte, error) {
	var newest time.Time
	tree := fstest.MapFS{".": {Mode: fs.ModeDir | 0o755}}
	for i := range files.Length() {
		file := files.Index(i)
		member := &fstest.MapFile{Mode: fs.ModeDir | 0o755}
		if file.Get("buffer").Truthy() {
			member = &fstest.MapFile{Mode: 0o644, Data: content(file), ModTime: time.UnixMilli(int64(file.Get("modified").Float()))}
			if member.ModTime.After(newest) {
				newest = member.ModTime
			}
		}
		tree[file.Get("path").String()] = member
	}
	for _, member := range tree {
		if member.Mode.IsDir() {
			member.ModTime = newest
		}
	}
	source, err := unixarchive.New(tree, ".", unixarchive.Options{RootName: name, Small: true})
	if err != nil {
		return "", nil, err
	}
	data, report, err := payload.ReadAll(context.Background(), source, 0)
	if err == nil && report.WarningCount() > 0 {
		err = errors.New("could not archive the complete folder")
	}
	return source.Filename(), data, err
}

// load returns the name and the bytes of what the message asks to send. A
// seed stands for the file of a test run.
func load(message js.Value) (string, []byte, error) {
	if seed := message.Get("seed"); seed.Truthy() {
		s, err := runfile.ParseSeed(seed.String())
		if err != nil {
			return "", nil, err
		}
		data, err := s.Bytes(message.Get("size").Int())
		return runfile.Name, data, err
	}
	name, files := message.Get("name").String(), message.Get("files")
	if message.Get("folder").Bool() {
		return pack(name, files)
	}
	return name, content(files.Index(0)), nil
}

// prepare starts a worker's stream, in place of the one before.
func prepare(_ js.Value, args []js.Value) any {
	message := args[0]
	name, data, err := load(message)
	if err != nil {
		return err.Error()
	}
	run := message.Get("seed").Truthy()
	// Like the HTTP sender, send all 2^32 part indices before one
	// repeats.
	const redundancy = math.MaxFloat64
	switch message.Get("backend").String() {
	case "qr":
		level, err := qrstream.ParseLevel(message.Get("ecc").String())
		if err != nil {
			return err.Error()
		}
		s, err := qrstream.Encode(name, data, &qrstream.Options{Fountain: true, Redundancy: redundancy, Still: true, ModulePx: 1, Level: level, NoEarlyName: message.Get("noEarlyName").Truthy()})
		if err != nil {
			return err.Error()
		}
		next, still = nextQR(s), s.Still
	case "jab":
		s, err := jabstream.Encode(name, data, &jabstream.Options{Fountain: true, Redundancy: redundancy, Still: !run, Test: message.Get("test").Truthy(), Plan: plan(message), NoEarlyName: message.Get("noEarlyName").Truthy()})
		if err != nil {
			return err.Error()
		}
		jab, next, part, drawn = s, nextJAB, 0, nil
		still = func() bool { return jab.Still() }
	default:
		return "unknown barcode type"
	}
	return nil
}

func change(_ js.Value, args []js.Value) any {
	if jab == nil {
		return "no JAB stream to change"
	}
	s, err := jab.WithPlan(plan(args[0]))
	if err != nil {
		return err.Error()
	}
	jab = s
	return nil
}

func frame(_ js.Value, _ []js.Value) any {
	if next == nil {
		return "sender not prepared"
	}
	im, err := next()
	if err != nil {
		return err.Error()
	}
	if im == nil {
		return nil
	}
	packed, err := modulestream.Append(nil, im)
	if err != nil {
		return err.Error()
	}
	code := js.Global().Get("Uint8Array").New(len(packed))
	js.CopyBytesToJS(code, packed)
	drawn := map[string]any{"width": im.Rect.Dx(), "height": im.Rect.Dy(), "still": still(), "code": code}
	if jab != nil {
		drawn["fileID"] = fmt.Sprintf("%08x", jab.FileID())
	}
	return drawn
}

func main() {
	js.Global().Set("servePrepare", js.FuncOf(prepare))
	js.Global().Set("serveChange", js.FuncOf(change))
	js.Global().Set("serveFrame", js.FuncOf(frame))
	select {}
}
