package receive

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/srlehn/serve/internal/barcodestream"
)

func receiver(t *testing.T, options ReceiverOptions) *Receiver {
	t.Helper()
	r, err := NewReceiver(options)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// add gives the codes to the receiver and returns the last update.
func add(t *testing.T, r *Receiver, codes [][]byte) Update {
	t.Helper()
	var update Update
	for i, code := range codes {
		var err error
		if update, err = r.Add(code, time.Now()); err != nil {
			t.Fatalf("code %d of %d: %v", i, len(codes), err)
		}
	}
	return update
}

func filesIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestReceiver(t *testing.T) {
	type sent struct {
		id    uint32
		data  []byte
		codes [][]byte
	}
	var files []sent
	for i, options := range [][]barcodestream.Option{nil, {barcodestream.WithFountain(1), barcodestream.WithEarlyName()}} {
		data := noise(3000 + i)
		id, codes := sealedStream(t, `/a/folder\f.bin`, data, options...)
		files = append(files, sent{id, data, codes})
	}
	r := receiver(t, ReceiverOptions{})
	for round := range 2 {
		added := make([]int, len(files))
		done := make([]bool, len(files))
		for i := range files[1].codes {
			for n, file := range files {
				if i >= len(file.codes) || done[n] {
					continue
				}
				code := file.codes[i]
				update, err := r.Add(code, time.Now())
				if err != nil || update.FileID != file.id || !slices.Equal(update.Parts, FrameParts(code)) {
					t.Fatalf("file %d, code %d: %+v, %v", n, i, update, err)
				}
				added[n] += update.New
				if done[n] = update.Done; !done[n] {
					if again, err := r.Add(code, time.Now()); err != nil || again.New != 0 || again.Have != update.Have {
						t.Fatalf("file %d, code %d again: %+v, %v", n, i, again, err)
					}
					if update.Name != `` && update.Name != `f.bin` {
						t.Fatalf("file %d is called %q", n, update.Name)
					}
					continue
				}
				if update.File == nil || update.File.Name != `f.bin` || !bytes.Equal(update.File.Data, file.data) {
					t.Fatalf("file %d is not the one sent", n)
				}
				if added[n] < update.Total {
					t.Errorf("file %d of %d parts came with %d new ones", n, update.Total, added[n])
				}
				if again, err := r.Add(code, time.Now()); err != nil || !again.Repeat || !again.Done || again.File != nil || again.New != 0 {
					t.Errorf("file %d once complete: %+v, %v", n, again, err)
				}
			}
		}
		if slices.Contains(done, false) || len(r.Transfers()) != 0 {
			t.Fatalf("round %d: complete %v, unfinished %v", round, done, r.Transfers())
		}
		for _, file := range files {
			r.Forget(file.id)
		}
	}

	misread := bytes.Clone(files[0].codes[0])
	misread[20] ^= 1
	for _, tt := range []struct {
		content []byte
		want    error
	}{
		{nil, ErrForeign},
		{[]byte(`https://example.org/a/longer/address`), ErrForeign},
		{misread, ErrFrameChecksum},
		{misread[:10], ErrFrameTooShort},
		{Seal([]byte("qS\xf0 of a version to come")), ErrRefused},
	} {
		if _, err := r.Add(tt.content, time.Now()); !errors.Is(err, tt.want) {
			t.Errorf("%q: %v, want %v", tt.content, err, tt.want)
		}
	}
}

// A file that turns out too large only once all of it is there stays refused
// while its codes repeat, or it would be received again and again.
func TestReceiverRefuses(t *testing.T) {
	id, codes := sealedStream(t, `zeros.bin`, make([]byte, 64<<10))
	r := receiver(t, ReceiverOptions{Limits: Limits{DecodedBytes: 32 << 10}})
	add(t, r, codes[:len(codes)-1])
	for range 2 {
		update, err := r.Add(codes[len(codes)-1], time.Now())
		if !errors.Is(err, ErrRefused) || update.FileID != id || update.Total == 0 || update.Have != update.Total || update.Done || update.File != nil {
			t.Fatalf("%+v, %v, want it refused", update, err)
		}
	}
	r.Forget(id)
	if update, err := r.Add(codes[0], time.Now()); (err == nil) != (len(codes) > 1) || update.Have == 0 {
		t.Errorf("once forgotten: %+v, %v", update, err)
	}
}

// A receiver of files passes over the codes of a test run, also in the middle
// of a transfer, and only one that asks for them takes them.
func TestReceiverPassesOverTests(t *testing.T) {
	data := noise(3000)
	_, files := sealedStream(t, `a.bin`, data)
	_, tests := sealedStream(t, `a.bin`, data, barcodestream.WithTest())
	r := receiver(t, ReceiverOptions{})
	add(t, r, files[:1])
	for _, code := range tests {
		if update, err := r.Add(code, time.Now()); err != ErrTest || update.Total != 0 || !FrameTest(code) {
			t.Fatalf("a code of a test run gave %+v, %v", update, err)
		}
	}
	if transfers := r.Transfers(); len(transfers) != 1 || FrameTest(files[0]) {
		t.Errorf("transfers = %+v", transfers)
	}
	if update := add(t, r, files[1:]); !update.Done {
		t.Errorf("the file is not complete: %+v", update)
	}
	for _, code := range tests { // the finished file has the same ID
		if update, err := r.Add(code, time.Now()); err != ErrTest || update.Repeat {
			t.Fatalf("a code of a test run after the file gave %+v, %v", update, err)
		}
	}
	if update := add(t, receiver(t, ReceiverOptions{Limits: Limits{Tests: true}}), tests); !update.Done {
		t.Errorf("the test file is not complete: %+v", update)
	}
}

// The content of a code is of one stream. Frames of another in it are passed
// over and touch neither transfer.
func TestReceiverTakesOneStreamFromACode(t *testing.T) {
	a, codesA := sealedStream(t, `a.bin`, noise(3000))
	b, codesB := sealedStream(t, `b.bin`, []byte(`b`))
	for _, streams := range []int{1, 2} {
		r := receiver(t, ReceiverOptions{Limits: Limits{Streams: streams}})
		update, err := r.Add(slices.Concat(codesA[0], codesB[0]), time.Now())
		if err != nil || update.FileID != a || update.Done || len(update.Parts) != 1 {
			t.Errorf("%d streams: %+v, %v", streams, update, err)
		}
		if transfers := r.Transfers(); len(transfers) != 1 || transfers[0].FileID != a || transfers[0].Have != update.New {
			t.Errorf("%d streams: transfers = %+v", streams, transfers)
		}
		if update := add(t, r, codesB); update.FileID != b || !update.Done {
			t.Errorf("%d streams: the other file: %+v", streams, update)
		}
	}
}

// Abandoned transfers give way to new ones, those without a new part for the
// longest first, whether there are too many or they take too much room. One
// that is refused for itself displaces none.
func TestReceiverCrowded(t *testing.T) {
	for _, tt := range []struct{ size, left int }{{2000, 4}, {40000, 2}} {
		synctest.Test(t, func(t *testing.T) {
			dir := t.TempDir()
			r := receiver(t, ReceiverOptions{
				Limits: Limits{CollectedBytes: 100000, PayloadBytes: 1 << 20, Streams: 4}, Dir: dir, KeepFor: time.Hour,
			})
			var ids []uint32
			for i := range 6 {
				id, codes := sealedStream(t, `f.bin`, append([]byte{byte(i)}, noise(tt.size)...))
				ids = append(ids, id)
				add(t, r, codes[:2])
				time.Sleep(time.Second)
				if err := r.Save(); err != nil {
					t.Fatal(err)
				}
			}
			_, large := sealedStream(t, `f.bin`, noise(300000))
			if update, err := r.Add(large[0], time.Now()); !errors.Is(err, ErrRefused) || errors.Is(err, ErrNoRoom) || update.Total == 0 {
				t.Errorf("a transfer beyond the limits: %+v, %v", update, err)
			}
			var left []uint32
			for _, transfer := range r.Transfers() {
				left = append(left, transfer.FileID)
			}
			slices.Reverse(ids)
			if !slices.Equal(left, ids[:tt.left]) {
				t.Errorf("%d bytes: %x left of %x", tt.size, left, ids)
			}
			if names := filesIn(t, dir); len(names) != tt.left {
				t.Errorf("%d bytes: the files %v are left", tt.size, names)
			}
			// with less room the last ones stay
			less := receiver(t, ReceiverOptions{Limits: Limits{Streams: 1}, Dir: dir, KeepFor: time.Hour})
			if got := less.Transfers(); len(got) != 1 || got[0].FileID != ids[0] || len(filesIn(t, dir)) != 1 {
				t.Errorf("%d bytes: with room for one, %+v and %v are left", tt.size, got, filesIn(t, dir))
			}
		})
	}
}

// Transfers cut off when the app ends go on with another receiver, and a
// complete one leaves nothing behind.
func TestReceiverKeeps(t *testing.T) {
	for name, options := range map[string][]barcodestream.Option{`sequential`: nil, `fountain`: {barcodestream.WithFountain(1), barcodestream.WithEarlyName()}} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				data := noise(9000)
				id, codes := sealedStream(t, `f.bin`, data, options...)
				dir := filepath.Join(t.TempDir(), `new`)
				keep := ReceiverOptions{Dir: dir, KeepFor: time.Hour}
				first := receiver(t, keep)
				add(t, first, codes[:20])
				if names := filesIn(t, dir); len(names) != 0 {
					t.Errorf("saved at once: %v", names)
				}
				time.Sleep(savePause)
				add(t, first, codes[20:40]) // saves by itself
				synctest.Wait()
				if names := filesIn(t, dir); len(names) != 1 {
					t.Fatalf("not saved by itself: %v", names)
				}
				time.Sleep(time.Minute)
				if err := first.Save(); err != nil {
					t.Fatal(err)
				}
				want := first.Transfers()

				second := receiver(t, keep)
				if got := second.Transfers(); len(got) != 1 || got[0].FileID != id || got[0].Have != want[0].Have ||
					got[0].Total != want[0].Total || got[0].Name != want[0].Name || !got[0].Last.Equal(want[0].Last) {
					t.Fatalf("restored %+v, want %+v", got, want)
				}
				if update := add(t, second, codes[:40]); update.New != 0 {
					t.Errorf("a code from before counts as new: %+v", update)
				}
				start := time.Now()
				var update Update
				for _, code := range codes[40:] {
					if update = add(t, second, [][]byte{code}); update.Done {
						break
					}
					time.Sleep(100 * time.Millisecond)
				}
				if update.File == nil || !bytes.Equal(update.File.Data, data) {
					t.Fatalf("the file is not the one sent: %+v", update.Progress)
				}
				rest := float64((update.Total - want[0].Have) * PartLen)
				if got := second.Goodput(id, time.Now()).File; got < 0.99*rest/time.Since(start).Seconds() || got > 1.01*rest/time.Since(start).Seconds() {
					t.Errorf("goodput %g of the file, want only that of the rest", got)
				}
				synctest.Wait()
				if names := filesIn(t, dir); len(names) != 0 {
					t.Errorf("a complete file left %v", names)
				}
			})
		})
	}
}

// What the store kept of a transfer is lost when its sender goes on the other
// way, also if the first code of that brings as many parts. All of the file then
// counts for its rate.
func TestReceiverGoodputAfterAnotherWay(t *testing.T) {
	data := noise(9000)
	id, before := sealedStream(t, `f.bin`, data)
	_, codes := sealedStream(t, `f.bin`, data, barcodestream.WithFountain(1), barcodestream.WithEarlyName())
	keep := ReceiverOptions{Dir: t.TempDir(), KeepFor: time.Hour}
	first := receiver(t, keep)
	add(t, first, before[:1])
	if err := first.Save(); err != nil {
		t.Fatal(err)
	}
	var rates []float64
	for name, r := range map[string]*Receiver{`with parts from the store`: receiver(t, keep), `new`: receiver(t, ReceiverOptions{})} {
		at := time.Now()
		for i, code := range codes {
			update, err := r.Add(code, at)
			if err != nil {
				t.Fatal(err)
			}
			if i == 0 && name != `new` && !update.Restarted {
				t.Fatalf("%s: %+v", name, update.Progress)
			}
			if update.Done {
				break
			}
			at = at.Add(100 * time.Millisecond)
		}
		rates = append(rates, r.Goodput(id, at).File)
	}
	if rates[0] == 0 || rates[0] != rates[1] {
		t.Errorf("rates of the file: %v", rates)
	}
}

func TestReceiverKeepsForATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, codes := sealedStream(t, `f.bin`, noise(9000))
		dir := t.TempDir()
		r := receiver(t, ReceiverOptions{Dir: dir, KeepFor: time.Hour})
		check := func(what string, files int) {
			t.Helper()
			if err := r.Save(); err != nil {
				t.Fatal(err)
			}
			if names := filesIn(t, dir); len(names) != files || len(r.Transfers()) != 1 {
				t.Errorf("%s: files %v, transfers %v", what, names, r.Transfers())
			}
		}
		add(t, r, codes[:3])
		check(`new`, 1)
		time.Sleep(time.Hour)
		check(`too old`, 0)
		r.SetKeepFor(2 * time.Hour)
		check(`kept for longer`, 1)
		r.SetKeepFor(0)
		check(`not kept`, 0)
		r.SetKeepFor(2 * time.Hour)
		check(`kept again`, 1)
		time.Sleep(time.Hour)
		if left := receiver(t, ReceiverOptions{Dir: dir, KeepFor: time.Hour}).Transfers(); len(left) != 0 || len(filesIn(t, dir)) != 0 {
			t.Errorf("a later receiver took %v, which is too old", left)
		}
	})
}

// A sender that one films for long brings nothing new in the end, and its
// transfer stays all the same.
func TestReceiverKeepsWhatItSees(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		id, codes := sealedStream(t, `f.bin`, noise(9000))
		options := ReceiverOptions{Limits: Limits{Streams: 2}, Dir: t.TempDir(), KeepFor: time.Hour}
		r := receiver(t, options)
		add(t, r, codes[:3])
		if err := r.Save(); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(options.Dir, filesIn(t, options.Dir)[0])
		stat := func() os.FileInfo {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			return info
		}
		first, times := stat(), make(map[time.Time]bool)
		for range 90 * 6 {
			time.Sleep(10 * time.Second)
			add(t, r, codes[:1])
			synctest.Wait()
			times[stat().ModTime()] = true
		}
		if last := r.Transfers()[0].Last; !last.Equal(time.Now()) {
			t.Errorf("last seen %v ago", time.Since(last))
		}
		if !os.SameFile(first, stat()) || len(times) > 91 {
			t.Errorf("the file has %d times and is the first one: %t", len(times), os.SameFile(first, stat()))
		}
		if err := r.Save(); err != nil {
			t.Fatal(err)
		}
		if got := receiver(t, options).Transfers(); len(got) != 1 || !got[0].Last.Equal(time.Now()) {
			t.Errorf("a later receiver has %+v", got)
		}

		// a short time is noted in time, also if the app then ends at once
		options.KeepFor = 30 * time.Second
		r.SetKeepFor(options.KeepFor)
		for range 9 {
			time.Sleep(10 * time.Second)
			add(t, r, codes[:1])
			synctest.Wait()
		}
		time.Sleep(10 * time.Second)
		if got := receiver(t, options).Transfers(); len(got) != 1 {
			t.Errorf("a receiver made shortly after the last code has %+v", got)
		}

		// room is made by the one not seen for the longest time
		_, second := sealedStream(t, `g.bin`, noise(9001))
		_, third := sealedStream(t, `h.bin`, noise(9002))
		add(t, r, second[:3])
		time.Sleep(time.Second)
		add(t, r, codes[:1])
		time.Sleep(time.Second)
		add(t, r, third[:3])
		if got := r.Transfers(); len(got) != 2 || got[1].FileID != id {
			t.Errorf("transfers left: %+v", got)
		}
	})
}

func TestReceiverDamagedFiles(t *testing.T) {
	_, codes := sealedStream(t, `f.bin`, noise(90000))
	dir := t.TempDir()
	options := ReceiverOptions{Dir: dir, KeepFor: time.Hour}
	r := receiver(t, options)
	for i, code := range codes { // with gaps, for frames of their own
		if i%3 != 0 {
			add(t, r, [][]byte{code})
		}
	}
	if err := r.Save(); err != nil {
		t.Fatal(err)
	}
	have := r.Transfers()[0].Have
	path := filepath.Join(dir, filesIn(t, dir)[0])
	whole, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	flipped := bytes.Clone(whole)
	flipped[len(flipped)/2] ^= 1
	for _, tt := range []struct {
		name    string
		content []byte
		most    bool // of the parts are restored
	}{
		{`whole`, whole, true},
		{`one bit`, flipped, true},
		{`cut`, whole[:len(whole)-10], true},
		{`empty`, nil, false},
		{`noise`, noise(5000), false},
		{`a cut length`, whole[:3], false},
		{`a cut frame`, whole[:20], false},
		{`a long frame`, []byte{0xff, 0xff, 0xff, 0xff, 1}, false},
		{`one byte of a length at the end`, append(bytes.Clone(whole), 0xff), true},
		{`three bytes of a length at the end`, append(bytes.Clone(whole), 0xff, 0xff, 0xff), true},
	} {
		if err := errors.Join(os.WriteFile(path, tt.content, 0o600), os.WriteFile(path+newSuffix, whole, 0o600),
			os.WriteFile(filepath.Join(dir, `foreign`), nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		got := receiver(t, options).Transfers()
		if runtime.ReadMemStats(&after); after.TotalAlloc-before.TotalAlloc > 16<<20 {
			t.Errorf("%s: reading it took %d bytes", tt.name, after.TotalAlloc-before.TotalAlloc)
		}
		if tt.most != (len(got) == 1) || tt.most && got[0].Have < have/3 {
			t.Errorf("%s: restored %+v of %d parts", tt.name, got, have)
		}
		want := []string{`foreign`}
		if tt.most {
			want = []string{filepath.Base(path), `foreign`}
		}
		names := filesIn(t, dir)
		slices.Sort(want)
		if !slices.Equal(names, want) {
			t.Errorf("%s: left %v, want %v", tt.name, names, want)
		}
	}
}

// A phone that is locked can keep its files from being read for a while.
func TestReceiverUnreadableFile(t *testing.T) {
	_, codes := sealedStream(t, `f.bin`, noise(9000))
	dir := t.TempDir()
	options := ReceiverOptions{Dir: dir, KeepFor: time.Hour}
	r := receiver(t, options)
	add(t, r, codes[:20])
	if err := r.Save(); err != nil {
		t.Fatal(err)
	}
	have := r.Transfers()[0].Have
	path := filepath.Join(dir, filesIn(t, dir)[0])
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path); !errors.Is(err, fs.ErrPermission) {
		t.Skip(`files cannot be made unreadable here`)
	}
	r = receiver(t, options)
	add(t, r, codes[20:30])
	if got := r.Transfers(); len(got) != 1 || got[0].Have >= have {
		t.Fatalf("restored %+v from a file that cannot be read", got)
	}
	if err := r.Save(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(); err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]*Receiver{`this`: r, `a later`: receiver(t, options)} {
		if got := r.Transfers(); len(got) != 1 || got[0].Have != have*3/2 {
			t.Errorf("%s receiver has %+v, want %d parts", name, got, have*3/2)
		}
	}
}

func TestReceiverGoodput(t *testing.T) {
	id, codes := sealedStream(t, `f.bin`, noise(3000))
	r := receiver(t, ReceiverOptions{})
	at := time.Unix(1000, 0)
	next := 0
	size := 0 // of the parts in a code
	var update Update
	step := func(n int) {
		t.Helper()
		for range n {
			var err error
			if update, err = r.Add(codes[next], at); err != nil {
				t.Fatal(err)
			}
			if next++; next == 1 {
				size = update.New * PartLen
			}
			at = at.Add(250 * time.Millisecond)
		}
	}
	near := func(what string, got, want float64) {
		t.Helper()
		if got < 0.99*want || got > 1.01*want {
			t.Errorf("%s: %g, want %g", what, got, want)
		}
	}
	step(20)
	now := at.Add(-250 * time.Millisecond) // of the last code
	near(`live`, r.Goodput(id, now).Live, float64(size)*4)
	near(`average`, r.Goodput(id, now).Average, float64(20*size)/4.75)
	if _, err := r.Add(codes[3], at); err != nil {
		t.Fatal(err)
	}
	near(`average after a repeat`, r.Goodput(id, now).Average, float64(20*size)/4.75)
	at = at.Add(4 * time.Second)
	if got := r.Goodput(id, at); got.Live != 0 || got.File != 0 {
		t.Errorf("with nothing read: %+v", got)
	}
	step(len(codes) - next)
	if !update.Done {
		t.Fatalf("not complete: %+v", update.Progress)
	}
	seconds := at.Add(-250 * time.Millisecond).Sub(time.Unix(1000, 0)).Seconds()
	for _, now := range []time.Time{at, at.Add(time.Hour)} {
		near(`file`, r.Goodput(id, now).File, float64(update.Total*PartLen)/seconds)
	}
	if got := r.Goodput(1, at); got != (Goodput{}) {
		t.Errorf("of no transfer: %+v", got)
	}
}

// Codes that are decoded side by side come in any order, which changes neither
// what the last seconds brought nor when the file was complete.
func TestReceiverGoodputOutOfOrder(t *testing.T) {
	id, codes := sealedStream(t, `f.bin`, noise(400))
	start := time.Unix(1000, 0)
	r := receiver(t, ReceiverOptions{})
	size := 0.
	give := func(n int, seconds float64) Update {
		t.Helper()
		update, err := r.Add(codes[n], start.Add(time.Duration(seconds*float64(time.Second))))
		if err != nil {
			t.Fatal(err)
		}
		return update
	}
	give(0, 2)
	size = float64(give(1, 1).New * PartLen)
	if got, want := r.Goodput(id, start.Add(4500*time.Millisecond)).Live, size/3; got < 0.99*want || got > 1.01*want {
		t.Errorf("live = %g, want %g", got, want)
	}
	give(len(codes)-1, 11)
	var update Update
	for n := 2; n < len(codes)-1; n++ {
		update = give(n, 10-float64(n)/100)
	}
	if want := float64(update.Total*PartLen) / 10; !update.Done || r.Goodput(id, start).File != want {
		t.Errorf("file = %g, want %g, %+v", r.Goodput(id, start).File, want, update.Progress)
	}
}

func TestReceiverConcurrentUse(t *testing.T) {
	r := receiver(t, ReceiverOptions{Limits: Limits{Streams: 2}, Dir: t.TempDir(), KeepFor: time.Hour})
	var wg sync.WaitGroup
	for i := range 4 {
		id, codes := sealedStream(t, `f.bin`, append([]byte{byte(i)}, noise(6000)...))
		wg.Go(func() {
			for range 3 {
				for _, code := range codes {
					if _, err := r.Add(code, time.Now()); err != nil {
						t.Error(err)
					}
				}
				r.Forget(id)
			}
		})
		wg.Go(func() {
			for range 20 {
				if err := r.Save(); err != nil {
					t.Error(err)
				}
				r.Transfers()
				r.Goodput(id, time.Now())
				r.SetKeepFor(time.Duration(i) * time.Hour)
			}
		})
	}
	wg.Wait()
	if err := r.Save(); err != nil {
		t.Error(err)
	}
	for _, name := range filesIn(t, r.store.dir) {
		if strings.HasSuffix(name, newSuffix) {
			t.Errorf("%s is left", name)
		}
	}
}

func TestSafeName(t *testing.T) {
	for name, want := range map[string]string{
		`photo 1.jpg`: `photo 1.jpg`, `grüße.txt`: `grüße.txt`, `/etc/passwd`: `passwd`, `..\..\a.exe`: `a.exe`, `a/`: `a`,
		"a\x00b\n.txt": `ab.txt`, ``: `received`, `.`: `received`, `a/..`: `received`, `\`: `received`, "..\x01": `received`,
	} {
		if got := SafeName(name); got != want {
			t.Errorf("SafeName(%q) = %q, want %q", name, got, want)
		}
	}
}
