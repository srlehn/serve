package receive

import (
	"github.com/srlehn/serve/internal/barcodestream"
)

// Progress reports collection state after a frame was added. In
// sequential mode Have counts the frames held of Total; in fountain
// mode it counts the source blocks recovered of Total.
type Progress = barcodestream.Progress

// Limits bounds what a Collector holds: frame bytes across all streams
// in progress, one stream's assembled payload, its decompressed output,
// and the number of streams in progress. A field that is zero or
// negative selects its default. zstd's working memory follows its
// window, which the collector bounds at the 8 MiB the sender uses.
type Limits = barcodestream.Limits

// Collector reassembles files from sealed frames supplied in any order;
// duplicates, as a repeating loop produces, are free. It is safe for
// concurrent use.
type Collector struct {
	core *barcodestream.Collector
}

// NewCollector returns a collector bounded by limits. Call Forget after
// consuming a stream to release its share of them.
func NewCollector(limits Limits) *Collector {
	return &Collector{core: barcodestream.NewCollector(limits)}
}

// AddBytes verifies and registers a sealed frame. A frame that fails
// the envelope check is rejected before any header field is read or
// collector state is touched.
func (c *Collector) AddBytes(sealed []byte) (Progress, error) {
	frame, err := OpenFrame(sealed)
	if err != nil {
		return Progress{}, err
	}
	return c.core.AddBytes(frame)
}

// Missing lists the frame indices still needed for a sequential stream.
// A fountain stream needs no particular frame, so it returns nil.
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
