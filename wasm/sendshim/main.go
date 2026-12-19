//go:build js && wasm

// Browser-side QR/JAB sender. The worker requests one frame at a time;
// no frame cache or HTTP server is needed.
package main

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"iter"
	"math"
	"syscall/js"

	"github.com/srlehn/serve/jabstream"
	"github.com/srlehn/serve/qrstream"
)

var frames iter.Seq2[image.Image, error]
var next func() (image.Image, error, bool)
var stop func()

func prepare(_ js.Value, args []js.Value) any {
	if stop != nil {
		stop()
		stop = nil
	}
	frames = nil
	data := make([]byte, args[2].Get("byteLength").Int())
	js.CopyBytesToGo(data, args[2])
	// Like the HTTP sender, send all 2^32 part indices before one
	// repeats.
	const redundancy = math.MaxFloat64
	switch args[0].String() {
	case "qr":
		s, err := qrstream.Encode(args[1].String(), data, &qrstream.Options{Fountain: true, Redundancy: redundancy, ModulePx: 1})
		if err != nil {
			return err.Error()
		}
		frames = s.Frames()
	case "jab":
		s, err := jabstream.Encode(args[1].String(), data, &jabstream.Options{Fountain: true, Redundancy: redundancy, ModulePx: 1, Plan: jabstream.Plan{Colors: args[3].Int(), ECC: args[4].Int()}})
		if err != nil {
			return err.Error()
		}
		frames = s.Frames()
	default:
		return "unknown barcode type"
	}
	next, stop = iter.Pull2(frames)
	return nil
}

func frame(_ js.Value, _ []js.Value) any {
	if frames == nil {
		return "sender not prepared"
	}
	im, err, ok := next()
	if !ok {
		stop()
		next, stop = iter.Pull2(frames)
		im, err, ok = next()
	}
	if err != nil {
		return err.Error()
	}
	if !ok {
		return "empty stream"
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, im); err != nil {
		return fmt.Sprintf("encode PNG: %v", err)
	}
	out := js.Global().Get("Uint8Array").New(buf.Len())
	js.CopyBytesToJS(out, buf.Bytes())
	return out
}

func main() {
	js.Global().Set("servePrepare", js.FuncOf(prepare))
	js.Global().Set("serveFrame", js.FuncOf(frame))
	select {}
}
