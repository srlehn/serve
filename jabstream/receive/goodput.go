package receive

import (
	"slices"
	"time"
)

// goodputWindow is the time that Goodput.Live covers.
const goodputWindow = 3 * time.Second

// Goodput is how fast a transfer brings new parts, in bytes a second, by the
// times at which the camera took the codes. A sender compresses a file, so
// these are not bytes of the file itself.
type Goodput struct {
	// Live is that of the last three seconds.
	Live float64
	// Average is that since the first new part.
	Average float64
	// File is that of the parts the file needs, 0 until it is complete and
	// for one that a single code brought.
	File float64
}

// Goodput returns the goodput of a transfer at a time, which should be on the
// clock of the times given to Add, so that it falls while nothing is read. That
// of a complete file stays. Parts from an earlier receiver do not count.
func (r *Receiver) Goodput(fileID uint32, now time.Time) Goodput {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t := r.transfers[fileID]; t != nil {
		return t.goodput(now)
	}
	return r.finished[fileID].goodput
}

// meter counts the bytes of new parts.
type meter struct {
	start  time.Time // the first of them
	end    time.Time // the last of them
	total  int
	recent []sample
}

type sample struct {
	at    time.Time
	bytes int
}

func (m *meter) add(bytes int, at time.Time) {
	if bytes == 0 {
		return
	}
	// codes decoded side by side come in any order
	if m.total == 0 || at.Before(m.start) {
		m.start = at
	}
	if at.After(m.end) {
		m.end = at
	}
	m.total += bytes
	m.expire(at)
	m.recent = append(m.recent, sample{at, bytes})
}

func (m *meter) expire(now time.Time) {
	from := now.Add(-goodputWindow)
	m.recent = slices.DeleteFunc(m.recent, func(s sample) bool { return !s.at.After(from) })
}

func (t *transfer) goodput(now time.Time) Goodput {
	m := &t.meter
	m.expire(now)
	live := 0
	for _, s := range m.recent {
		live += s.bytes
	}
	g := Goodput{Live: float64(live) / goodputWindow.Seconds()}
	if m.total > 0 && now.After(m.start) {
		g.Average = float64(m.total) / now.Sub(m.start).Seconds()
	}
	return g
}
