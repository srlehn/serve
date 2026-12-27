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
	"image/draw"
	"io/fs"
	"iter"
	"math"
	"syscall/js"
	"testing/fstest"
	"time"

	"github.com/srlehn/jabcode/jabenc/gpu"
	"github.com/srlehn/serve/internal/payload"
	"github.com/srlehn/serve/internal/runfile"
	"github.com/srlehn/serve/jabstream"
	"github.com/srlehn/serve/qrstream"
	"github.com/srlehn/serve/unixarchive"
)

// sending is the stream being sent.
var sending sender

type sender interface {
	// frame returns the next code as a picture of one pixel per module, or
	// null while the still code that it returned last stays.
	frame() (js.Value, error)
	stop()
}

// ahead is the number of codes that the GPU makes at once, while those before
// them are shown. They share the way to it, and more of them would keep a weak
// one from drawing the screen. The processor saves nothing by it and makes them
// one by one.
const ahead = 4

// jabSender makes the codes of a JAB stream before the page asks for them, on
// the GPU where the browser has one.
type jabSender struct {
	stream *jabstream.Stream
	part   uint64 // the first one of the next code
	ctx    context.Context
	cancel context.CancelFunc
	ready  chan batch
	ended  chan struct{}
	shown  batch // the codes that are taken from ready, up to the one at
	at     int
	drawn  bool // the still code
}

// batch is some codes that were made together.
type batch struct {
	codes *gpu.Codes
	parts []uint64 // the first one of each code
	ms    float64  // spent on each code
	noGPU string   // why the processor made them, if it did
	err   error
}

// newJABSender goes on with the message of a stream from the part first. Only
// one sender has an encoder, so it waits until the one before it, if any, has
// ended, and of several quick changes only the last one opens an encoder.
func newJABSender(stream *jabstream.Stream, first uint64, before *jabSender) *jabSender {
	s := &jabSender{stream: stream, part: first, ready: make(chan batch), ended: make(chan struct{})}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	go func() {
		defer close(s.ended)
		if before != nil {
			<-before.ended
		}
		if s.ctx.Err() != nil {
			return
		}
		if err := s.encode(first); err != nil {
			select {
			case s.ready <- batch{err: err}:
			case <-s.ctx.Done():
			}
		}
	}()
	return s
}

func (s *jabSender) encode(first uint64) error {
	encoder, err := gpu.NewEncoder(s.stream.SymbolPlan())
	if err != nil {
		return err
	}
	defer encoder.Close()
	var parts []uint64
	var contents [][]byte
	size := 1 // the first code is there soonest alone
	for {
		for part, sealed := range s.stream.FrameBytesFrom(first) {
			parts, contents = append(parts, part), append(contents, sealed)
			if len(parts) < size {
				continue
			}
			from := time.Now()
			codes, err := encoder.Prepare(contents...)
			if err != nil {
				return err
			}
			made := batch{codes: codes, parts: parts, ms: time.Since(from).Seconds() * 1000 / float64(len(parts))}
			size = ahead
			if err := encoder.Fallback(); err != nil {
				made.noGPU, size = err.Error(), 1
			}
			select {
			case s.ready <- made:
			case <-s.ctx.Done():
				codes.Close()
				return nil
			}
			parts, contents = nil, nil
		}
		if s.stream.Still() {
			// its code stays with the encoder
			<-s.ctx.Done()
			return nil
		}
	}
}

func (s *jabSender) stop() {
	if s.shown.codes != nil {
		s.shown.codes.Close()
	}
	s.shown, s.at = batch{}, 0
	s.cancel()
}

// errStopped tells that a change of settings came before the code.
var errStopped = errors.New("sender stopped")

func (s *jabSender) frame() (js.Value, error) {
	if s.drawn {
		return js.Null(), nil
	}
	if s.at == len(s.shown.parts) {
		if s.shown.codes != nil {
			s.shown.codes.Close()
		}
		s.shown, s.at = batch{}, 0
		select {
		case s.shown = <-s.ready:
		case <-s.ctx.Done():
		}
		if s.ctx.Err() != nil {
			s.stop() // what came at the same moment goes too
			return js.Null(), errStopped
		}
		if err := s.shown.err; err != nil {
			return js.Null(), err
		}
	}
	picture, err := s.draw()
	if err != nil {
		return js.Null(), err
	}
	if s.drawn = s.stream.Still(); !s.drawn {
		s.part = s.shown.parts[s.at] + uint64(s.stream.PartsPerFrame())
	}
	s.at++
	return js.ValueOf(map[string]any{
		"image": picture, "still": s.drawn, "ms": s.shown.ms, "noGPU": s.shown.noGPU, "fileID": fmt.Sprintf("%08x", s.stream.FileID()),
	}), nil
}

// canvas takes the codes on their way to the page. A browser never gives a
// canvas a second way of drawing, so another one takes its place when the
// GPU is lost.
var canvas = newCanvas()

func newCanvas() js.Value { return js.Global().Get("OffscreenCanvas").New(1, 1) }

func resize(canvas js.Value, size image.Point) {
	if canvas.Get("width").Int() != size.X || canvas.Get("height").Int() != size.Y {
		canvas.Set("width", size.X)
		canvas.Set("height", size.Y)
	}
}

// draw returns the picture of the code at. It must not wait between drawing and
// taking the picture, since the browser clears a canvas of the GPU then.
func (s *jabSender) draw() (js.Value, error) {
	size := s.stream.SymbolPlan().ModuleDimensions()
	resize(canvas, size)
	err := s.shown.codes.Draw(canvas, s.at)
	if errors.Is(err, gpu.ErrCanvas) {
		canvas = newCanvas()
		resize(canvas, size)
		err = s.shown.codes.Draw(canvas, s.at)
	}
	if err != nil {
		return js.Null(), err
	}
	used := s.stream.Options()
	if !used.Plan.QuietZone {
		return canvas.Call("transferToImageBitmap"), nil
	}
	margin := used.MarginModules
	framed := newCanvas()
	resize(framed, size.Add(image.Pt(2*margin, 2*margin)))
	context := framed.Call("getContext", "2d")
	context.Set("fillStyle", "white")
	context.Call("fillRect", 0, 0, framed.Get("width"), framed.Get("height"))
	context.Call("drawImage", canvas, margin, margin)
	return framed.Call("transferToImageBitmap"), nil
}

// qrSender goes round the stream's loop, or draws its still code once.
type qrSender struct {
	stream *qrstream.Stream
	next   func() (*image.Paletted, error, bool)
	end    func()
	canvas js.Value
}

func newQRSender(stream *qrstream.Stream) *qrSender {
	s := &qrSender{stream: stream, canvas: newCanvas()}
	s.next, s.end = iter.Pull2(func(yield func(*image.Paletted, error) bool) {
		for {
			for im, err := range stream.Frames() {
				if !yield(im, err) {
					return
				}
			}
			for stream.Still() {
				if !yield(nil, nil) {
					return
				}
			}
		}
	})
	return s
}

func (s *qrSender) stop() { s.end() }

func (s *qrSender) frame() (js.Value, error) {
	im, err, _ := s.next()
	if im == nil || err != nil {
		return js.Null(), err
	}
	size := im.Rect.Size()
	picture := image.NewRGBA(image.Rectangle{Max: size})
	draw.Draw(picture, picture.Rect, im, im.Rect.Min, draw.Src)
	pixels := js.Global().Get("Uint8ClampedArray").New(len(picture.Pix))
	js.CopyBytesToJS(pixels, picture.Pix)
	resize(s.canvas, size)
	s.canvas.Call("getContext", "2d").Call("putImageData", js.Global().Get("ImageData").New(pixels, size.X, size.Y), 0, 0)
	return js.ValueOf(map[string]any{"image": s.canvas.Call("transferToImageBitmap"), "still": s.stream.Still()}), nil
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

// Like the HTTP sender, send all 2^32 part indices before one repeats.
const redundancy = math.MaxFloat64

func qrOptions(message js.Value) (qrstream.Options, error) {
	level, err := qrstream.ParseLevel(message.Get("ecc").String())
	return qrstream.Options{Fountain: true, Redundancy: redundancy, Still: true, ModulePx: 1, Level: level, NoEarlyName: message.Get("noEarlyName").Truthy()}, err
}

// jabOptions reads the options of a transfer, or of a test run's stream, which
// has a seed.
func jabOptions(message js.Value) jabstream.Options {
	return jabstream.Options{Fountain: true, Redundancy: redundancy, Still: !message.Get("seed").Truthy(), Test: message.Get("test").Truthy(), Plan: plan(message), NoEarlyName: message.Get("noEarlyName").Truthy()}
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

// job counts the streams that prepare has begun. A change of settings goes on
// with the same one.
var job int

// prepare starts a worker's stream, in place of the one before.
func prepare(_ js.Value, args []js.Value) any {
	message := args[0]
	name, data, err := load(message)
	if err != nil {
		return err.Error()
	}
	job++
	switch message.Get("backend").String() {
	case "qr":
		options, err := qrOptions(message)
		if err != nil {
			return err.Error()
		}
		s, err := qrstream.Encode(name, data, &options)
		if err != nil {
			return err.Error()
		}
		begin(newQRSender(s))
	case "jab":
		options := jabOptions(message)
		s, err := jabstream.Encode(name, data, &options)
		if err != nil {
			return err.Error()
		}
		begin(newJABSender(s, 0, begun()))
	default:
		return "unknown barcode type"
	}
	return nil
}

// begun returns the JAB stream being sent, if it is one.
func begun() *jabSender {
	s, _ := sending.(*jabSender)
	return s
}

func begin(next sender) {
	if sending != nil {
		sending.stop()
	}
	sending = next
}

// change gives the stream being sent other settings.
func change(_ js.Value, args []js.Value) any {
	switch before := sending.(type) {
	case *qrSender:
		options, err := qrOptions(args[0])
		if err != nil {
			return err.Error()
		}
		s, err := before.stream.WithOptions(options)
		if err != nil {
			return err.Error()
		}
		begin(newQRSender(s))
	case *jabSender:
		s, err := before.stream.WithOptions(jabOptions(args[0]))
		if err != nil {
			return err.Error()
		}
		begin(newJABSender(s, before.part, before))
	default:
		return "no stream to change"
	}
	return nil
}

// frame returns a promise, because a code can come from the GPU, for which the
// browser has to go on meanwhile. It gives undefined if another stream was
// prepared by then: whoever wants a code of that asks for it anew, and this one
// would be missing among them.
func frame(_ js.Value, _ []js.Value) any {
	var executor js.Func
	executor = js.FuncOf(func(_ js.Value, settle []js.Value) any {
		executor.Release()
		of := job
		go func() {
			for {
				from := sending
				if from == nil {
					settle[1].Invoke("sender not prepared")
					return
				}
				code, err := from.frame()
				if errors.Is(err, errStopped) {
					if job != of {
						settle[0].Invoke(js.Undefined())
						return
					}
					continue // one with other settings has taken its place
				}
				if err != nil {
					settle[1].Invoke(err.Error())
					return
				}
				settle[0].Invoke(code)
				return
			}
		}()
		return nil
	})
	return js.Global().Get("Promise").New(executor)
}

// warm opens the GPU and has its programs compiled, which all later encoders
// share. That it fails is told by the encoder that a stream opens.
func warm(js.Value, []js.Value) any {
	go func() {
		small, err := jabstream.Encode("", nil, &jabstream.Options{Plan: jabstream.Plan{Version: 6}})
		if err != nil {
			return
		}
		encoder, err := gpu.NewEncoder(small.SymbolPlan())
		if err != nil {
			return
		}
		defer encoder.Close()
		for sealed := range small.FrameBytes() {
			if codes, err := encoder.Prepare(sealed); err == nil {
				codes.Close()
			}
			return
		}
	}()
	return nil
}

func main() {
	js.Global().Set("serveWarm", js.FuncOf(warm))
	js.Global().Set("servePrepare", js.FuncOf(prepare))
	js.Global().Set("serveChange", js.FuncOf(change))
	js.Global().Set("serveFrame", js.FuncOf(frame))
	select {}
}
