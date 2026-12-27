package framekeep

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

var start = time.UnixMilli(1e12)

// album does what an app does with the answers of a Keeper.
type album struct {
	*Keeper
	frames map[string]Frame
	taken  int
}

func (a *album) take(of string, outcome Outcome, at time.Duration, size int64) string {
	a.taken++
	f := Frame{ID: fmt.Sprint(a.taken), Of: of, Outcome: outcome, At: start.Add(at), Size: size}
	a.frames[f.ID] = f
	for _, id := range a.Add(f) {
		delete(a.frames, id)
	}
	return f.ID
}

func (a *album) count(of string, outcome Outcome) (times []time.Duration) {
	for _, f := range a.frames {
		if f.Of == of && f.Outcome == outcome {
			times = append(times, f.At.Sub(start))
		}
	}
	slices.Sort(times)
	return times
}

// A few failures in a long run of codes that are read stay, whenever they come,
// and what is kept of the others is from all of their time.
func TestRareOutcomesStay(t *testing.T) {
	a := album{New(20), map[string]Frame{}, 0}
	rare := map[string]bool{}
	for i := range 2000 {
		outcome := Whole
		if i == 3 || i == 1000 || i == 1990 {
			outcome = Found
		}
		id := a.take(`step 1`, outcome, time.Duration(i)*time.Second, 1)
		if outcome == Found {
			rare[id] = true
		}
	}
	for id := range rare {
		if _, ok := a.frames[id]; !ok {
			t.Errorf("%s was given up", id)
		}
	}
	whole := a.count(`step 1`, Whole)
	if len(whole) != 17 {
		t.Fatalf("%d of the read ones are kept, want 17", len(whole))
	}
	if whole[0] != 0 {
		t.Errorf("the first one is from %v", whole[0])
	}
	for i, at := range whole {
		next := 2000 * time.Second
		if i+1 < len(whole) {
			next = whole[i+1]
		}
		if gap := next - at; gap > 260*time.Second {
			t.Errorf("none is kept for %v after %v", gap, at)
		}
	}
}

// Codes that are read, and frames that were never decoded, take no room from
// failures, and the best failure stays whenever it comes.
func TestFailuresComeFirst(t *testing.T) {
	a := album{New(12), map[string]Frame{}, 0}
	var best string
	for i := range 600 {
		at := time.Duration(i) * time.Second
		a.take(`step 1`, Whole, at, 1)
		a.take(`step 1`, NotDecoded, at, 1)
		id := fmt.Sprint(`found `, i)
		f := Frame{ID: id, Of: `step 1`, Outcome: Found, At: start.Add(at), Size: 1, Near: float64(i%50) / 100}
		if i == 77 {
			best, f.Near = id, 0.9
		}
		a.frames[id] = f
		for _, id := range a.Add(f) {
			delete(a.frames, id)
		}
	}
	if whole, found, not := len(a.count(`step 1`, Whole)), len(a.count(`step 1`, Found)), len(a.count(`step 1`, NotDecoded)); whole != references || found != 12-references || not != 0 {
		t.Errorf("kept are %d read ones, %d failures and %d that were not decoded", whole, found, not)
	}
	if _, ok := a.frames[best]; !ok {
		t.Error("the failure that was nearest to being read was given up")
	}
}

// Later steps find room beside the earlier ones.
func TestStepsShareTheRoom(t *testing.T) {
	a := album{New(30), map[string]Frame{}, 0}
	for step := range 5 {
		for i := range 100 {
			a.take(fmt.Sprint(`step `, step), Whole, time.Duration(100*step+i)*time.Second, 1)
		}
	}
	for step := range 5 {
		if n := len(a.count(fmt.Sprint(`step `, step), Whole)); n < 5 || n > 7 {
			t.Errorf("step %d has %d pictures, want about 6", step, n)
		}
	}
}

// Whatever comes, the pictures fit, and the Keeper knows the same as the app,
// also after the app has sent some.
func TestLimit(t *testing.T) {
	const limit = 1000
	random := rand.New(rand.NewPCG(1, 2))
	a := album{New(limit), map[string]Frame{}, 0}
	for i := range 5000 {
		a.take(fmt.Sprint(random.IntN(8)), Outcome(random.IntN(5)), time.Duration(i+random.IntN(20)-10)*time.Second, random.Int64N(1200))
		if i%50 == 0 {
			for _, id := range slices.Sorted(maps.Keys(a.frames))[:1] {
				delete(a.frames, id)
				a.Remove(id)
			}
		}
		size, known := int64(0), 0
		for _, f := range a.frames {
			size += f.Size
		}
		for _, frames := range a.groups {
			known += len(frames)
			if !slices.IsSortedFunc(frames, func(a, b Frame) int { return a.At.Compare(b.At) }) {
				t.Fatal("a group is not in the order of time")
			}
		}
		if size > limit || size != a.size || known != len(a.frames) {
			t.Fatalf("after %d pictures: %d bytes, the keeper counts %d; %d pictures, it knows %d", i+1, size, a.size, len(a.frames), known)
		}
	}
	a.Remove(`never there`)
}

// Pictures differ in size. One that finds no room in the end must not have cost
// any other.
func TestNothingIsGivenUpInVain(t *testing.T) {
	a := album{New(100), map[string]Frame{}, 0}
	first := []string{a.take(`a`, Found, 0, 30), a.take(`a`, Found, 1, 30), a.take(`b`, Found, 2, 40)}
	f := Frame{ID: `large`, Of: `c`, Outcome: Found, At: start.Add(3), Size: 95}
	if gone := a.Add(f); !slices.Equal(gone, []string{f.ID}) {
		t.Errorf("given up are %v, want only the new one", gone)
	}
	known := 0
	for _, frames := range a.groups {
		known += len(frames)
	}
	if known != len(first) || a.size != 100 {
		t.Errorf("%d pictures with %d bytes stay", known, a.size)
	}
	// one that fits after the others made room for it stays
	f = Frame{ID: `fits`, Of: `c`, Outcome: Found, At: start.Add(4), Size: 25}
	if gone := a.Add(f); len(gone) != 1 || gone[0] != first[0] && gone[0] != first[1] {
		t.Errorf("given up are %v, want one of the two of a kind", gone)
	}
}

// Where each group has one picture only, a new group waits for room.
func TestFullOfSinglePictures(t *testing.T) {
	a := album{New(3), map[string]Frame{}, 0}
	first := []string{a.take(`a`, Found, 0, 1), a.take(`b`, Found, 1, 1), a.take(`c`, Found, 2, 1)}
	late := a.take(`d`, Found, 3, 1)
	for _, id := range first {
		if _, ok := a.frames[id]; !ok {
			t.Errorf("%s was given up", id)
		}
	}
	if _, ok := a.frames[late]; ok {
		t.Error("there are more pictures than fit")
	}
	a.take(`e`, Found, 4, 4)
	if len(a.frames) != len(first) {
		t.Error("a picture that never fits took the place of others")
	}
}
