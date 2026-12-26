package webui

import (
	"net/http"
	"net/url"
	"sync"
)

// CodedFile keeps the last file that a page sends, compressed and coded. A page
// asks for a new stream with each change of a setting, and what is slow in a
// large file is the same for all of them. S is the type of its streams, each of
// which can be had with other settings.
type CodedFile[S any] struct {
	mu   sync.Mutex
	key  string
	last *codedFile[S]
}

type codedFile[S any] struct {
	mu     sync.Mutex
	stream S
	ok     bool
}

// Get returns a stream of what req asks to send, with the settings of whichever
// request had it coded. That is this one, by means of prepare, unless the page
// says with "send" that it goes on with what it sent already. The file is sent
// as it was then, so a receiver can finish it although it has changed. If
// prepare fails it has answered req, and the next request tries again.
func (c *CodedFile[S]) Get(req *http.Request, prepare func() (S, bool)) (S, bool) {
	query := req.URL.Query()
	send := query.Get(`send`)
	if send == `` {
		return prepare()
	}
	// the page chooses send, so it must not stand for the file alone
	key := req.URL.Path + `?` + url.Values{`send`: {send}, `file`: query[`file`]}.Encode()
	c.mu.Lock()
	if c.last == nil || c.key != key {
		c.key, c.last = key, new(codedFile[S])
	}
	file := c.last
	c.mu.Unlock()

	// Of several quick changes the later ones wait for the first one's work.
	file.mu.Lock()
	defer file.mu.Unlock()
	if !file.ok {
		file.stream, file.ok = prepare()
	}
	return file.stream, file.ok
}
