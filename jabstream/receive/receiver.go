package receive

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/srlehn/serve/internal/barcodestream"
)

// PartLen is the size of a part in bytes.
const PartLen = barcodestream.PartLen

var (
	// ErrForeign is the error for a code that has nothing to do with a
	// stream, such as an ordinary JAB Code.
	ErrForeign = errors.New(`receive: the code belongs to no stream`)
	// ErrRefused is the error for a code of a transfer that the receiver
	// does not take, as for its size.
	ErrRefused = errors.New(`receive: the transfer is refused`)
	// ErrNoRoom is the error of a Collector for a code that it has no room
	// for beside the other streams it holds, but would have without them.
	ErrNoRoom = barcodestream.ErrNoRoom
	// ErrTest is the error for a code of a test run without Limits.Tests. A
	// Receiver gives it for each such code and keeps nothing of it.
	ErrTest = barcodestream.ErrTest
)

// ReceiverOptions configures a Receiver.
type ReceiverOptions struct {
	// Limits bounds what the unfinished transfers hold together. Without
	// room for a code, the transfers not seen for the longest time are
	// dropped, but only if that makes room.
	Limits Limits
	// Dir, if set, is a folder for this receiver alone, in which it keeps
	// the unfinished transfers for a receiver made later. It is made if it
	// is missing.
	Dir string
	// KeepFor is how long after its last code a transfer stays in Dir.
	KeepFor time.Duration
}

// Receiver receives files from the codes of any number of transfers, one
// after the other or in turns, for an app that runs for long: abandoned
// transfers make room for others, a file is received once however long its
// codes repeat, and transfers can outlast the app. It is safe for concurrent
// use.
type Receiver struct {
	files    sync.Mutex // held while Save runs, and taken before mu
	sequence Sequence
	tests    bool // as in Limits

	mu        sync.Mutex
	collector *Collector
	transfers map[uint32]*transfer
	finished  map[uint32]finished
	store     store
}

// transfer is an unfinished transfer.
type transfer struct {
	Transfer
	meter    meter
	restored int       // parts that came from the store
	changed  bool      // since it was stored
	stored   time.Time // that of its file
}

// finished is what remains of a transfer that has all of its parts. The ID
// is the checksum of its bytes, so receiving it again gives the same.
type finished struct {
	total   int
	refused bool
	goodput Goodput
}

// Transfer describes an unfinished transfer.
type Transfer struct {
	FileID uint32
	// Have and Total are as in Progress.
	Have, Total int
	// Name and Size are the file's, once known.
	Name string
	Size int64
	// Last is when its last code came, also one without a new part: whoever
	// films a sender has not given up the file.
	Last time.Time
}

// File is a received file.
type File struct {
	Name string // as SafeName returns it
	Data []byte
}

// Update is what a code brought.
type Update struct {
	// Progress is that of the code's transfer. Its Name is as SafeName
	// returns it.
	Progress
	// Parts are those of each frame in the code, one for each symbol read.
	Parts []Parts
	// File is set by the code that completes it.
	File *File
	// Repeat tells that the file was received before.
	Repeat bool
}

// NewReceiver returns a receiver, which goes on with the transfers in the
// folder of the options.
func NewReceiver(options ReceiverOptions) (*Receiver, error) {
	r := &Receiver{
		tests:     options.Limits.Tests,
		collector: NewCollector(options.Limits),
		transfers: make(map[uint32]*transfer),
		finished:  make(map[uint32]finished),
	}
	if options.Dir != `` {
		r.store = store{dir: options.Dir, keepFor: options.KeepFor, unread: make(map[uint32]bool)}
		if err := r.open(); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// Add takes the content of a code, or of the symbols read of it, joined in
// docking order, and when the camera took it. Docked symbols count without the
// first one of their code, once a code of the same sender was read shortly
// before. An error is ErrForeign, one of OpenFrame for a misread code, ErrTest,
// or ErrRefused. With ErrRefused the update tells the transfer.
func (r *Receiver) Add(content []byte, captured time.Time) (Update, error) {
	content = r.sequence.Complete(content)
	frame, err := OpenFrame(content)
	if err != nil {
		// a docked symbol without its first one starts like no text in UTF-8
		if !Framed(content) && (len(content) == 0 || content[0]>>6 != docked>>14) {
			err = ErrForeign
		}
		return Update{}, err
	}
	id, ok := barcodestream.FrameID(frame)
	if !ok {
		return Update{}, fmt.Errorf("%w: its format is unknown", ErrRefused)
	}
	if !r.tests && barcodestream.FrameTest(frame) {
		// a file received before may have the same ID
		return Update{}, ErrTest
	}
	update := Update{Parts: FrameParts(content)}
	r.mu.Lock()
	defer r.mu.Unlock()
	if f, ok := r.finished[id]; ok {
		update.Progress = Progress{FileID: id, Have: f.total, Total: f.total, Done: !f.refused}
		update.Repeat = !f.refused
		if f.refused {
			return update, ErrRefused
		}
		return update, nil
	}
	p, err := r.collect(id, content)
	update.Progress = p
	if err != nil {
		return update, fmt.Errorf("%w: %w", ErrRefused, err)
	}
	t := r.take(p, time.Now())
	t.meter.add(p.New*PartLen, captured)
	if !p.Done {
		r.saveSoon(t)
		return update, nil
	}
	name, data, err := r.collector.FileByID(id)
	end := t.meter.end
	goodput := t.goodput(end)
	if end.After(t.meter.start) {
		// parts beyond the file's own and those from an earlier receiver
		// say nothing about how fast this file came
		goodput.File = float64(max(0, t.Total-t.restored)*PartLen) / end.Sub(t.meter.start).Seconds()
	}
	r.finished[id] = finished{total: p.Total, refused: err != nil, goodput: goodput}
	r.drop(id)
	if err != nil {
		update.Done = false
		return update, fmt.Errorf("%w: %w", ErrRefused, err)
	}
	update.File = &File{Name: SafeName(name), Data: data}
	return update, nil
}

// collect gives the collector a code, and drops other transfers as long as
// that makes room for it.
func (r *Receiver) collect(id uint32, content []byte) (Progress, error) {
	added, restarted := 0, false
	for {
		p, err := r.add(content)
		added, restarted = added+p.New, restarted || p.Restarted
		p.New, p.Restarted = added, restarted
		if !errors.Is(err, ErrNoRoom) {
			return p, err
		}
		var oldest *transfer
		for other, t := range r.transfers {
			if other != id && (oldest == nil || t.Last.Before(oldest.Last)) {
				oldest = t
			}
		}
		if oldest == nil {
			return p, err
		}
		r.drop(oldest.FileID)
	}
}

func (r *Receiver) add(content []byte) (Progress, error) {
	p, err := r.collector.AddBytes(content)
	if t := r.transfers[p.FileID]; t != nil && p.Restarted {
		t.restored = 0
	}
	if p.Name != `` {
		p.Name = SafeName(p.Name)
	}
	return p, err
}

// take records the progress that a code brought its transfer at a time.
func (r *Receiver) take(p Progress, at time.Time) *transfer {
	t := r.transfers[p.FileID]
	if t == nil {
		t = &transfer{Transfer: Transfer{FileID: p.FileID, Last: at}}
		r.transfers[p.FileID] = t
	}
	t.Have, t.Total, t.Name, t.Size = p.Have, p.Total, p.Name, p.Size
	if p.New > 0 {
		t.changed = true
	}
	if at.After(t.Last) {
		t.Last = at
	}
	return t
}

// drop drops an unfinished transfer, in the store too.
func (r *Receiver) drop(id uint32) {
	r.collector.Forget(id)
	delete(r.transfers, id)
	r.store.remove(id)
}

// Forget drops an unfinished transfer, and lets a file received before be
// received again.
func (r *Receiver) Forget(fileID uint32) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.finished, fileID)
	r.drop(fileID)
}

// Transfers returns the unfinished transfers, the one seen last first.
func (r *Receiver) Transfers() []Transfer {
	r.mu.Lock()
	defer r.mu.Unlock()
	transfers := make([]Transfer, 0, len(r.transfers))
	for t := range maps.Values(r.transfers) {
		transfers = append(transfers, t.Transfer)
	}
	slices.SortFunc(transfers, func(a, b Transfer) int {
		return cmp.Or(b.Last.Compare(a.Last), cmp.Compare(a.FileID, b.FileID))
	})
	return transfers
}

// SafeName returns the last element of a file name from a stream, which may
// come from a stranger, without control characters, so that it cannot name a
// folder or a file elsewhere. Both / and \ separate elements, whatever the
// system.
func SafeName(name string) string {
	name = strings.Map(func(c rune) rune {
		switch {
		case c == '\\':
			return '/'
		case unicode.IsControl(c):
			return -1
		}
		return c
	}, name)
	switch base := path.Base(name); base {
	case `.`, `..`, `/`:
		return `received`
	default:
		return base
	}
}
