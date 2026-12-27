// Package framekeep chooses which camera pictures a phone keeps from tests, when
// there is no serve that takes them and room for only a few.
//
// The first or the last pictures of a test show one moment many times over, and
// mostly codes that were read. What helps to improve a decoder is rare. So
// pictures compete only with others that show the same, by what the camera
// looked at and what the decoder made of it, and each such group keeps pictures
// from all of its time.
//
// The apps share the package so that the pictures of different phones can be
// compared. It holds no pictures, and leaves the files to the app.
package framekeep

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"
)

// Outcome is what the decoder made of a frame.
type Outcome int

const (
	// NotDecoded is a frame that was left out because all decoders were busy.
	// It tells nothing about reading, so it is kept only while there is room.
	NotDecoded Outcome = iota
	// Nothing is a frame in which no code was found. Whether there is one in it
	// only the frames around it tell, or a run of tests, so an app leaves out
	// those of a time in which it found none for seconds.
	Nothing
	Found  // a code was found and nothing of it read
	Partly // some of the symbols of a code were read
	Whole  // all of it was read
)

// references is how many pictures of codes that were read whole a group keeps
// to compare the others with. More of them are given up before any failure.
const references = 2

// Frame is a picture that an app could keep.
type Frame struct {
	ID string // the app's name for it
	// Of is what the camera looked at, such as a step of a run or a file, and
	// whatever else makes a picture one of its own kind, such as that the phone
	// moved, or that what was read is wrong.
	Of      string
	Outcome Outcome
	At      time.Time
	Size    int64 // in bytes, with what belongs to it, such as its depth picture
	// Near is how near the frame came to being read, up to 1, or 0 if that is
	// not known: the share of the checks of its decoder that did not fail.
	Near float64
}

type group struct {
	of      string
	outcome Outcome
}

// Keeper knows the pictures that are kept. It is not safe for concurrent use.
type Keeper struct {
	limit  int64
	size   int64
	groups map[group][]Frame // by time
}

// New returns a Keeper of pictures with at most limit bytes together.
func New(limit int64) *Keeper {
	return &Keeper{limit: limit, groups: make(map[group][]Frame)}
}

// Add takes a picture in and returns the IDs of those that the app has to give
// up for it, or only its own if it finds no room. An app that starts again adds
// the pictures that it still has.
func (k *Keeper) Add(f Frame) (drop []string) {
	if f.Size > k.limit {
		return []string{f.ID}
	}
	added := group{f.Of, f.Outcome}
	at := k.insert(added, f)
	type given struct {
		by    group
		frame Frame
	}
	var gone []given
	for k.size > k.limit {
		// Where every group has one picture, the new one goes: what is there
		// already is as rare.
		from, index := added, at
		if giver := k.giver(added); len(k.groups[giver]) > 1 {
			from, index = giver, crowded(k.groups[giver])
		} else if giver.outcome == NotDecoded {
			from, index = giver, 0
		}
		if from == added && index == at {
			// Without the new one all others fit, also those that were to make
			// room for it.
			k.remove(from, index)
			for _, g := range gone {
				k.insert(g.by, g.frame)
			}
			return []string{f.ID}
		}
		gone = append(gone, given{from, k.remove(from, index)})
		if from == added && index < at {
			at--
		}
	}
	for _, g := range gone {
		drop = append(drop, g.frame.ID)
	}
	return drop
}

// insert returns the place of the picture in its group.
func (k *Keeper) insert(g group, f Frame) int {
	at, _ := slices.BinarySearchFunc(k.groups[g], f.At, func(f Frame, at time.Time) int { return f.At.Compare(at) })
	k.groups[g] = slices.Insert(k.groups[g], at, f)
	k.size += f.Size
	return at
}

// Remove forgets a picture that the app has sent or deleted.
func (k *Keeper) Remove(id string) {
	for g, frames := range k.groups {
		if i := slices.IndexFunc(frames, func(f Frame) bool { return f.ID == id }); i >= 0 {
			k.remove(g, i)
			return
		}
	}
}

func (k *Keeper) remove(g group, i int) Frame {
	f := k.groups[g][i]
	k.size -= f.Size
	if k.groups[g] = slices.Delete(k.groups[g], i, i+1); len(k.groups[g]) == 0 {
		delete(k.groups, g)
	}
	return f
}

// giver returns the group that gives up a picture: one that was not decoded, or
// else one with more references than needed, or else any, and of these the
// largest, or the one of the new picture if it is as large.
func (k *Keeper) giver(added group) group {
	rank := func(g group) (spare, size, tie int) {
		size = len(k.groups[g])
		switch {
		case g.outcome == NotDecoded:
			spare = 2
		case g.outcome == Whole && size > references:
			spare = 1
		}
		if g == added {
			tie = 1
		}
		return spare, size, tie
	}
	groups := slices.Collect(maps.Keys(k.groups))
	return slices.MaxFunc(groups, func(a, b group) int {
		aSpare, aSize, aTie := rank(a)
		bSpare, bSize, bTie := rank(b)
		return cmp.Or(aSpare-bSpare, aSize-bSize, aTie-bTie, int(a.outcome-b.outcome), strings.Compare(a.of, b.of))
	})
}

// crowded returns which of the pictures, of which there are several, is missed
// least: of the two that are nearest in time, the one that is nearer to its
// other neighbor. The first one stays. The last one does not, or each new
// picture would take the place of the one before it, and nothing would be kept
// between the first ones and the newest. The one that came nearest to being read
// stays as well, as it shows what a small improvement is worth.
func crowded(frames []Frame) int {
	best := 0
	for i, f := range frames {
		if f.Near > frames[best].Near {
			best = i
		}
	}
	gap := func(i int) time.Duration { // between the pictures i-1 and i
		switch i {
		case 0:
			return 1<<63 - 1
		case len(frames):
			return -1
		}
		return frames[i].At.Sub(frames[i-1].At)
	}
	nearest := 1
	for i := 2; i < len(frames); i++ {
		if gap(i) < gap(nearest) {
			nearest = i
		}
	}
	if other := nearest - 1; best == nearest || best != other && gap(other) < gap(nearest+1) {
		return other
	}
	return nearest
}
