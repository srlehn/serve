//go:build js && wasm

// Browser-side QR/JAB sender. The worker requests one frame at a time;
// no frame cache or HTTP server is needed. A JAB stream changes its
// symbol plan without a new start: it goes on with the parts after the
// last ones sent, so a receiver keeps its progress and gets new parts.
package main

import (
	"errors"
	"image"
	"iter"
	"math"
	"syscall/js"

	"github.com/srlehn/serve/internal/modulestream"
	"github.com/srlehn/serve/jabstream"
	"github.com/srlehn/serve/qrstream"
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
	p := jabstream.Plan{Colors: settings.Get("colors").Int(), ECC: settings.Get("ecc").Int(), Single: settings.Get("single").Truthy(), NoQuietZone: settings.Get("noQuietZone").Truthy()}
	if area := settings.Get("area"); area.Truthy() {
		p.Area = image.Pt(area.Index(0).Int(), area.Index(1).Int())
	}
	return p
}

// prepare starts a worker's one stream.
func prepare(_ js.Value, args []js.Value) any {
	data := make([]byte, args[2].Get("byteLength").Int())
	js.CopyBytesToGo(data, args[2])
	// Like the HTTP sender, send all 2^32 part indices before one
	// repeats.
	const redundancy = math.MaxFloat64
	switch args[0].String() {
	case "qr":
		level, err := qrstream.ParseLevel(args[3].Get("ecc").String())
		if err != nil {
			return err.Error()
		}
		s, err := qrstream.Encode(args[1].String(), data, &qrstream.Options{Fountain: true, Redundancy: redundancy, Still: true, ModulePx: 1, Level: level, NoEarlyName: args[3].Get("noEarlyName").Truthy()})
		if err != nil {
			return err.Error()
		}
		next, still = nextQR(s), s.Still
	case "jab":
		s, err := jabstream.Encode(args[1].String(), data, &jabstream.Options{Fountain: true, Redundancy: redundancy, Still: true, Plan: plan(args[3]), NoEarlyName: args[3].Get("noEarlyName").Truthy()})
		if err != nil {
			return err.Error()
		}
		jab, next = s, nextJAB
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
	return map[string]any{"width": im.Rect.Dx(), "height": im.Rect.Dy(), "still": still(), "code": code}
}

func main() {
	js.Global().Set("servePrepare", js.FuncOf(prepare))
	js.Global().Set("serveChange", js.FuncOf(change))
	js.Global().Set("serveFrame", js.FuncOf(frame))
	select {}
}
