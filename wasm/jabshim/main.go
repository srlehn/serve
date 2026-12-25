//go:build js && wasm

// The browser-side jabstream receiver, the JAB Code peer of the
// qrstream shim. Exposes
//
//	jabstreamScanFrame(imageData, done), done taking {fileID, have, total, done, sameAsLast, name?, data?} | {text} | {error, recoverable} | {miss, reason}
//
// on the JS global with the same result protocol as the QR shim. A
// callback takes the result because the decoder may wait for WebGPU,
// whose promises resolve only once the call from JS has returned.
// Camera frames flow through one persistent jabcode Stream decoder
// (frames of a live camera are one coherent sequence), the per-frame
// CRC-32C envelope is verified before any header field is read, and
// collection state stays bounded: only the stream currently being
// assembled is held, only the most recently completed stream is
// remembered for sameAsLast suppression.
//
// The content of an ordinary JAB Code, one that is no frame of a stream,
// is returned as text. Only a code that was read whole counts as one,
// since parts of it would look complete, and none does while a stream is
// being assembled, so that a code beside the sender does not end it.
//
// A frame that holds no decodable JAB symbol or fails the envelope
// check is an unusable frame, not an error; the miss result names
// the reason so the worker can ship it to the diagnostic log while
// the page keeps treating it as a plain miss. Collector failures are
// recoverable: assembled state is dropped and the symbol decoder
// reset so the next frame starts clean.
//
// With record set in imageData the result is instead what a hands-free test
// run notes of the frame, {outcome, file_id?, seq?, seqs?, error?} as in the
// records at /diag, and nothing of the code is kept: such a run shows codes
// that others pass over, of files worth nothing.
package main

import (
	"errors"
	"fmt"
	"image"
	"sync"
	"syscall/js"

	"github.com/srlehn/jabcode"
	"github.com/srlehn/serve/jabstream/receive"
)

// maxFramePixels bounds the RGBA allocation for one camera frame.
// The page downscales to 1024 pixels of width; this leaves headroom
// without letting a malformed message allocate gigabytes.
const maxFramePixels = 4096 * 4096

func main() {
	decoder := jabcode.NewStream()
	c := receive.NewCollector(receive.Limits{})
	var sequence receive.Sequence
	var curID uint32 // stream currently being assembled
	var collecting bool
	var lastID uint32 // most recently completed stream
	var haveLast bool

	// The frame buffer is reused while the dimensions stay stable:
	// camera frames arrive at one fixed size, and a fresh
	// multi-megabyte allocation per frame grows the wasm heap faster
	// than the collector returns garbage. The Stream decoder copies
	// everything it carries across calls (working bitmaps, remembered
	// geometry, observation snapshots) and holds no reference into
	// the input pixels once a decode returns, so reuse is safe.
	var img *image.RGBA

	reset := func() {
		if collecting {
			c.Forget(curID)
			collecting = false
		}
		decoder.Reset()
	}

	// A miss result carries the reason so the worker can ship it to
	// the diagnostic log; the page still treats it as an unusable
	// frame.
	miss := func(reason string) js.Value {
		result := js.Global().Get(`Object`).New()
		result.Set(`miss`, true)
		result.Set(`reason`, reason)
		return result
	}

	scan := func(imageData js.Value) js.Value {
		w := imageData.Get(`width`).Int()
		h := imageData.Get(`height`).Int()
		if w <= 0 || h <= 0 || w > maxFramePixels/h {
			return miss(fmt.Sprintf(`bad frame dimensions %dx%d`, w, h))
		}
		if img == nil || img.Rect.Dx() != w || img.Rect.Dy() != h {
			img = image.NewRGBA(image.Rect(0, 0, w, h))
		}
		if n := js.CopyBytesToGo(img.Pix, imageData.Get(`data`)); n != len(img.Pix) {
			return miss(fmt.Sprintf(`pixel copy %d of %d bytes`, n, len(img.Pix)))
		}
		msg, err := decoder.DecodeMessage(img)
		content := msg.Data
		partial := (*jabcode.PartialError)(nil)
		if err != nil {
			content = nil
			if errors.As(err, &partial) {
				// each docked symbol carries a frame of its own, so
				// those that read count without the others, and the
				// sequence knows the header if the primary is missing
				for _, part := range partial.Parts {
					if data, ok := part.Bytes(); ok {
						content = append(content, data...)
					}
				}
			}
		}
		content = sequence.Complete(content)
		if imageData.Get(`record`).Truthy() {
			return record(content, partial != nil, err)
		}
		if err != nil && len(content) == 0 {
			return miss(fmt.Sprintf(`decode %dx%d: %v`, w, h, err))
		}
		if err == nil && len(content) > 0 && !receive.Framed(content) {
			if collecting {
				return miss(`ordinary code during a transfer`)
			}
			result := js.Global().Get(`Object`).New()
			result.Set(`text`, string(content))
			return result
		}
		if _, err = receive.OpenFrame(content); err != nil {
			// decoded symbol, but not an intact sealed qS frame
			return miss(fmt.Sprintf(`envelope (%d bytes): %v`, len(content), err))
		}
		id, ok := receive.FrameID(content)
		if !ok {
			return miss(`sealed frame with invalid qS header`)
		}
		if receive.FrameTest(content) {
			return miss(`a code of a test run`)
		}

		result := js.Global().Get(`Object`).New()
		result.Set(`fileID`, id)

		// the just-completed stream still in view: ignore, no
		// re-collection. Only the last stream is remembered.
		if haveLast && id == lastID {
			result.Set(`sameAsLast`, true)
			return result
		}

		// only one stream is assembled at a time: a different id means
		// the previous, unfinished one was abandoned - drop it
		if collecting && curID != id {
			c.Forget(curID)
		}
		curID, collecting = id, true

		prog, err := c.AddBytes(content)
		if err != nil {
			reset()
			return setError(result, err)
		}
		result.Set(`have`, prog.Have)
		result.Set(`total`, prog.Total)
		result.Set(`done`, prog.Done)
		result.Set(`name`, prog.Name) // empty until known
		result.Set(`size`, prog.Size)
		if prog.Done {
			name, data, err := c.FileByID(id)
			if err != nil {
				reset()
				return setError(result, err)
			}
			c.Forget(id) // free the assembled frames
			lastID, haveLast = id, true
			collecting = false
			setFile(result, name, data)
		}
		return result
	}

	// one frame at a time, since they share the decoder and its buffers
	var scanning sync.Mutex
	js.Global().Set(`jabstreamScanFrame`, js.FuncOf(func(_ js.Value, args []js.Value) any {
		imageData, done := args[0], args[1]
		go func() {
			scanning.Lock()
			defer scanning.Unlock()
			done.Invoke(scan(imageData))
		}()
		return nil
	}))
	select {} // keep the Go runtime alive for callbacks
}

// record names what a frame brought in the words of the receiving apps. It
// lists the symbols of every code, as a code that read whole may still have one
// whose frame is damaged.
func record(content []byte, partial bool, err error) js.Value {
	result := js.Global().Get(`Object`).New()
	id, ok := receive.FrameID(content)
	if !ok {
		if err == nil {
			_, err = receive.OpenFrame(content)
		}
		result.Set(`outcome`, `none`)
		result.Set(`error`, fmt.Sprint(err))
		return result
	}
	result.Set(`outcome`, `serve`)
	if partial {
		result.Set(`outcome`, `partial`)
	}
	seqs := js.Global().Get(`Array`).New()
	for _, parts := range receive.FrameParts(content) {
		seqs.Call(`push`, parts.First)
	}
	result.Set(`file_id`, fmt.Sprintf(`%08x`, id))
	result.Set(`seq`, seqs.Index(0))
	result.Set(`seqs`, seqs)
	return result
}

func setError(result js.Value, err error) js.Value {
	result.Set(`error`, err.Error())
	result.Set(`recoverable`, true)
	return result
}

func setFile(result js.Value, name string, data []byte) {
	buf := js.Global().Get(`Uint8Array`).New(len(data))
	js.CopyBytesToJS(buf, data)
	result.Set(`name`, name)
	result.Set(`data`, buf)
}
