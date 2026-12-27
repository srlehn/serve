package webui

import (
	"net/http"
	"net/url"
	"slices"
	"sync"
)

// maxCodedFiles is how many senders can be open at a time and all go on with
// what they sent. Each file stays in memory whole.
const maxCodedFiles = 4

// CodedFiles keeps the files that the last few pages sent, compressed and coded.
// A page asks for a new stream with each change of a setting, and what is slow in
// a large file is the same for all of them. S is the type of the streams, each of
// which can be had with other settings.
type CodedFiles[S any] struct {
	mu    sync.Mutex
	files []*codedFile[S] // the one asked for last is the first
}

type codedFile[S any] struct {
	key    string
	mu     sync.Mutex
	stream S
	ok     bool
}

// Get returns a stream of what req asks to send, with the settings of whichever
// request had it coded. That is this one, by means of prepare, unless the page
// says with "send" that it goes on with what it sent already. The file is sent
// as it was then, so a receiver can finish it although it has changed. If
// prepare fails it has answered req, and the next request tries again.
func (c *CodedFiles[S]) Get(req *http.Request, prepare func() (S, bool)) (S, bool) {
	query := req.URL.Query()
	send := query.Get(`send`)
	if send == `` {
		return prepare()
	}
	// the page chooses send, so it must not stand for the file alone
	key := req.URL.Path + `?` + url.Values{`send`: {send}, `file`: query[`file`]}.Encode()
	c.mu.Lock()
	file := &codedFile[S]{key: key}
	at := slices.IndexFunc(c.files, func(f *codedFile[S]) bool { return f.key == key })
	if at < 0 {
		at = min(len(c.files), maxCodedFiles-1)
	} else {
		file = c.files[at]
	}
	c.files = slices.Insert(slices.Delete(c.files, at, min(at+1, len(c.files))), 0, file)
	c.mu.Unlock()

	// Of several quick changes the later ones wait for the first one's work.
	file.mu.Lock()
	defer file.mu.Unlock()
	if !file.ok {
		file.stream, file.ok = prepare()
	}
	return file.stream, file.ok
}
