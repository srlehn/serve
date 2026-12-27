package receive

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"
)

const (
	// savePause is the least time between two saves that nobody asked for.
	// It grows to saveShare times what the last one took, as each writes all
	// of a transfer.
	savePause = 2 * time.Second
	saveShare = 20
	// seenPause is the least time between two notes that nobody asked for of
	// when a transfer was seen without a new part, or seenShare of the time for
	// which it is kept, if that is less.
	seenPause = time.Minute
	seenShare = 4
	// maxStoredFrame is above what Collector.Frames returns.
	maxStoredFrame = 1 << 16
	newSuffix      = `.new`
)

// store is the folder of a receiver. A file holds the frames of a transfer,
// each after its length in four bytes, is named by the ID in 8 hexadecimal
// digits and is as old as the last code.
type store struct {
	dir     string // empty for none
	keepFor time.Duration
	// unread are the files that could not be read, as on a phone that
	// encrypts them while it is locked. They are tried again and not
	// overwritten.
	unread map[uint32]bool
	saving bool      // a save that nobody asked for runs
	next   time.Time // the earliest time for another
}

func (s *store) path(id uint32) string { return filepath.Join(s.dir, fmt.Sprintf(`%08x`, id)) }

func (s *store) remove(id uint32) {
	if s.dir != `` {
		delete(s.unread, id)
		// what stays by an error is found again by the next receiver
		_ = os.Remove(s.path(id))
	}
}

// open reads the transfers in the store.
func (r *Receiver) open() error {
	if err := os.MkdirAll(r.store.dir, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(r.store.dir)
	if err != nil {
		return err
	}
	type file struct {
		id   uint32
		last time.Time
	}
	var files []file
	for _, entry := range entries {
		name := entry.Name()
		id, err := strconv.ParseUint(name[:min(8, len(name))], 16, 32)
		if err != nil {
			continue
		}
		switch path := r.store.path(uint32(id)); filepath.Join(r.store.dir, name) {
		case path + newSuffix: // the app ended while it was written
			_ = os.Remove(path + newSuffix)
		case path:
			if info, err := entry.Info(); err == nil {
				files = append(files, file{uint32(id), info.ModTime()})
			}
		}
	}
	// the last ones first, as the others may find no room
	slices.SortFunc(files, func(a, b file) int { return b.last.Compare(a.last) })
	for _, f := range files {
		r.restore(f.id)
	}
	for _, t := range r.transfers {
		t.changed, t.stored = false, t.Last
	}
	r.store.next = time.Now().Add(savePause)
	return nil
}

// restore reads a file of the store. The seal of each frame is checked, so a
// damaged file costs parts, never the received file. One that is too old, has
// nothing of use or finds no room beside the others is deleted.
func (r *Receiver) restore(id uint32) {
	info, err := os.Stat(r.store.path(id))
	if err != nil || time.Since(info.ModTime()) >= r.store.keepFor {
		r.store.remove(id)
		return
	}
	file, err := os.Open(r.store.path(id))
	if err != nil {
		r.store.unread[id] = true
		return
	}
	defer file.Close()
	in := bufio.NewReader(file)
	for {
		var length [4]byte
		var frame []byte
		_, err := io.ReadFull(in, length[:])
		if err == nil {
			n := binary.BigEndian.Uint32(length[:])
			if n > maxStoredFrame {
				break
			}
			frame = make([]byte, n)
			_, err = io.ReadFull(in, frame)
		}
		if err == io.EOF || errors.Is(err, io.ErrUnexpectedEOF) {
			break
		}
		if err != nil {
			r.store.unread[id] = true
			return
		}
		if got, ok := FrameID(frame); !ok || got != id {
			continue
		}
		p, err := r.add(frame)
		if errors.Is(err, ErrNoRoom) {
			r.drop(id)
			return
		}
		if err != nil {
			continue
		}
		r.take(p, info.ModTime()).restored += p.New
	}
	delete(r.store.unread, id)
	if r.transfers[id] == nil {
		r.store.remove(id)
	}
}

// SetKeepFor changes ReceiverOptions.KeepFor, from the next Save on. The
// receiver itself goes on with all transfers it has.
func (r *Receiver) SetKeepFor(keepFor time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.store.keepFor = keepFor
}

// Save writes what has changed to the folder of the options, if there is one,
// and deletes there what is too old. The receiver does so by itself from time
// to time while codes come in, so an app needs Save only before it may be
// ended and after SetKeepFor.
func (r *Receiver) Save() error {
	r.files.Lock()
	defer r.files.Unlock()
	r.mu.Lock()
	if r.store.dir == `` {
		r.mu.Unlock()
		return nil
	}
	for id := range r.store.unread {
		r.restore(id)
	}
	var ids []uint32
	for id := range r.transfers {
		ids = append(ids, id)
	}
	r.mu.Unlock()
	var errs []error
	for _, id := range ids {
		errs = append(errs, r.save(id))
	}
	return errors.Join(errs...)
}

// save writes one transfer. Only the writing itself leaves mu to others, so
// that a transfer dropped meanwhile leaves no file.
func (r *Receiver) save(id uint32) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	t := r.transfers[id]
	if t == nil || r.store.unread[id] {
		return nil
	}
	if time.Since(t.Last) >= r.store.keepFor {
		r.store.remove(id)
		t.changed = true // for a longer time set later
		return nil
	}
	if !t.changed {
		if !t.Last.After(t.stored) {
			return nil
		}
		if err := os.Chtimes(r.store.path(id), t.Last, t.Last); err != nil {
			t.changed = true // the file may be gone
			return err
		}
		t.stored = t.Last
		return nil
	}
	frames := r.collector.Frames(id)
	if frames == nil {
		return nil
	}
	t.changed = false
	path, last := r.store.path(id), t.Last
	r.mu.Unlock()
	err := writeFrames(path+newSuffix, frames, last)
	r.mu.Lock()
	if err == nil && r.transfers[id] == t {
		// the app may be ended at any time, and has the old file until then
		if err = os.Rename(path+newSuffix, path); err == nil {
			t.stored = last
			return nil
		}
	}
	_ = os.Remove(path + newSuffix)
	t.changed = true
	return err
}

func writeFrames(path string, frames [][]byte, last time.Time) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	out := bufio.NewWriter(file)
	for _, frame := range frames {
		// an error stays until Flush
		_, _ = out.Write(binary.BigEndian.AppendUint32(nil, uint32(len(frame))))
		_, _ = out.Write(frame)
	}
	return errors.Join(out.Flush(), file.Close(), os.Chtimes(path, last, last))
}

// saveSoon saves in the background if t has changed, or was seen for a while,
// and the last save is long enough ago. An error is left to the next Save, which
// tries again.
func (r *Receiver) saveSoon(t *transfer) {
	s := &r.store
	if s.dir == `` || s.keepFor <= 0 || !t.changed && t.Last.Sub(t.stored) < min(seenPause, s.keepFor/seenShare) || s.saving || time.Now().Before(s.next) {
		return
	}
	s.saving = true
	go func() {
		start := time.Now()
		_ = r.Save()
		end := time.Now()
		r.mu.Lock()
		defer r.mu.Unlock()
		s.saving = false
		s.next = end.Add(max(savePause, saveShare*end.Sub(start)))
	}()
}
