package receive

import (
	"github.com/srlehn/serve/internal/barcodestream"
)

// Progress reports collection state after a frame was added: Have of
// the message's Total parts are held, or in fountain mode as many coded
// parts, counted up to each source block's size. New counts the parts of
// the code that were not held and still help, without those that bring
// Name and Size, so it can be less than the code has.
type Progress = barcodestream.Progress

// Limits bounds what a Collector holds: frame bytes across all streams
// in progress, one stream's assembled payload, its decompressed output,
// and the number of streams in progress. A field that is zero or
// negative selects its default. zstd's working memory follows its
// window, which the collector bounds at the 8 MiB the sender uses.
type Limits = barcodestream.Limits

// Collector reassembles files from sealed frames supplied in any order
// and of any symbol plan, so a transfer goes on when the sender changes
// colors or error correction; duplicates, as a repeating loop or a
// camera reading one symbol several times produce, are free. It is safe
// for concurrent use.
type Collector struct {
	core *barcodestream.Collector
}

// NewCollector returns a collector bounded by limits. Call Forget after
// consuming a stream to release its share of them.
func NewCollector(limits Limits) *Collector {
	return &Collector{core: barcodestream.NewCollector(limits)}
}

// AddBytes verifies and registers a sealed frame, or every one of a
// code of docked symbols, whose contents it takes joined: those after
// the first do not name their stream. A frame that fails the envelope
// check is rejected before any header field is read or collector state
// is touched; it is an error if none passes. With any other error the
// progress still tells the stream and its Total.
func (c *Collector) AddBytes(sealed []byte) (Progress, error) {
	if _, err := OpenFrame(sealed); err != nil {
		return Progress{}, err
	}
	var progress Progress
	for frame := range frames(sealed) {
		p, err := c.core.AddBytes(frame)
		p.New += progress.New
		progress = p
		if err != nil {
			return progress, err
		}
	}
	return progress, nil
}

// Frames returns what is held of an unfinished stream as sealed frames,
// for AddBytes of a collector made later, so that a receiver can store
// them and go on after a restart. Each has to be passed on its own, and
// one that was damaged in storage is an error there and costs only its
// own parts. It returns nil for a stream that is not held or is complete.
func (c *Collector) Frames(fileID uint32) [][]byte {
	frames := c.core.Frames(fileID)
	for i, frame := range frames {
		frames[i] = Seal(frame)
	}
	return frames
}

// Missing lists the part indices still needed for a sequential stream.
// A fountain stream needs no particular part, so it returns nil.
func (c *Collector) Missing(fileID uint32) []int {
	return c.core.Missing(fileID)
}

// Forget drops a stream's collected frames, freeing their memory and
// their share of the limits.
func (c *Collector) Forget(fileID uint32) {
	c.core.Forget(fileID)
}

// Done reports whether any stream is complete.
func (c *Collector) Done() bool {
	return c.core.Done()
}

// File returns the first completely collected file.
func (c *Collector) File() (name string, data []byte, err error) {
	return c.core.File()
}

// FileByID returns a specific completed stream by its fileID, verified
// against it, with its original name.
func (c *Collector) FileByID(fileID uint32) (name string, data []byte, err error) {
	return c.core.FileByID(fileID)
}
