package usblink

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Phone is the end in the app. It is safe for concurrent use.
type Phone struct {
	url       string
	cable     net.Listener
	server    *http.Server
	transport *http.Transport
	free      chan *link // connections of serve that wait for a request
	done      chan struct{}
	close     sync.Once

	mu      sync.Mutex
	links   map[*link]struct{} // connections of serve, waiting or in use
	waiting int
	name    string
}

// link is a connection of serve.
type link struct {
	net.Conn
	phone *Phone
	ended chan error // gets the end of the watch over it

	mu    sync.Mutex
	taken bool // by a request, which ends the watch

	answered bool // serve has begun to answer the first request
}

// errTaken is the end of the watch over a connection that a request takes.
var errTaken = errors.New("usblink: a request takes the connection")

// NewPhone waits for serve on the other end of the cable until Close. iOS takes
// the ports from an app that it suspends, so an app closes the Phone when it
// goes to the background and makes a new one, with another URL, when it is back.
func NewPhone() (*Phone, error) {
	return newPhone(Port)
}

func newPhone(port int) (*Phone, error) {
	cable, err := net.Listen(`tcp4`, net.JoinHostPort(`127.0.0.1`, strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	app, err := net.Listen(`tcp4`, `127.0.0.1:0`)
	if err != nil {
		cable.Close()
		return nil, err
	}
	// Every app on the phone can connect to the port, so the path has a secret
	// that only this one knows. Otherwise the cable would open serve to them.
	secret := `/` + rand.Text()
	p := &Phone{
		url:   `http://` + app.Addr().String() + secret,
		cable: cable,
		free:  make(chan *link),
		done:  make(chan struct{}),
		links: make(map[*link]struct{}),
	}
	p.transport = &http.Transport{DialContext: p.dial, MaxIdleConnsPerHost: idle}
	proxy := &httputil.ReverseProxy{
		// the name is never looked up, as dial connects to nothing else
		Rewrite:   func(r *httputil.ProxyRequest) { r.SetURL(&url.URL{Scheme: `http`, Host: `localhost`}) },
		Transport: p.transport,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			http.Error(w, `the cable: `+err.Error(), http.StatusBadGateway)
		},
	}
	p.server = &http.Server{
		ReadHeaderTimeout: patience,
		Handler: http.StripPrefix(secret, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			// Without it the server closes the body of the request once the
			// answer begins. The transport may still look for its end then,
			// takes that for a failure, and cuts the answer off.
			http.NewResponseController(w).EnableFullDuplex()
			proxy.ServeHTTP(w, req)
		})),
	}
	go p.server.Serve(app)
	go func() {
		for {
			conn, err := cable.Accept()
			if err != nil {
				return
			}
			go p.wait(conn)
		}
	}()
	return p, nil
}

// URL is that of serve for the app, without a slash at its end. A request that
// does not get to serve, as without a cable, has the status 502.
func (p *Phone) URL() string { return p.url }

// Computer returns the name of the computer on the cable, and whether serve
// runs there.
func (p *Phone) Computer() (name string, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.links) == 0 {
		return ``, false
	}
	return p.name, true
}

// Close ends the waiting and all requests under way.
func (p *Phone) Close() {
	p.close.Do(func() {
		close(p.done)
		p.cable.Close()
		p.server.Close()
		p.transport.CloseIdleConnections()
	})
}

// wait keeps a connection of serve until a request needs it.
func (p *Phone) wait(conn net.Conn) {
	name, err := readGreeting(conn)
	if err != nil {
		conn.Close()
		return
	}
	l := &link{Conn: conn, phone: p, ended: make(chan error, 1)}
	p.mu.Lock()
	p.links[l] = struct{}{}
	p.waiting++
	p.name = name
	p.mu.Unlock()

	gone := make(chan struct{})
	silent := false
	go func() {
		err := l.watch()
		silent = errors.Is(err, errSilent)
		l.ended <- err
		close(gone)
	}()
	select {
	case p.free <- l:
	case <-gone:
		l.Close()
	case <-p.done:
		l.Close()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.waiting--
	if p.waiting > 0 {
		return
	}
	select {
	case <-gone:
		// With the last one the cable is silent. The requests under way get no
		// answer any more, and nothing else would tell them.
		if silent {
			for l := range p.links {
				go l.Close()
			}
		}
	default:
	}
}

// dial takes a connection of serve for a request. Without any it fails at once,
// so that an app loses no time before it takes the network.
func (p *Phone) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	for {
		if _, ok := p.Computer(); !ok {
			return nil, errors.New(`no serve is on it`)
		}
		select {
		case l := <-p.free:
			if !l.take() {
				l.Close()
				continue
			}
			return l, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-p.done:
			return nil, net.ErrClosed
		}
	}
}

// watch answers the signs of life of serve until a request takes the connection
// or none comes any more, as when the cable was unplugged.
func (l *link) watch() error {
	next := make([]byte, 1)
	for {
		l.mu.Lock()
		if l.taken {
			l.mu.Unlock()
			return errTaken
		}
		l.SetDeadline(time.Now().Add(pause + patience))
		l.mu.Unlock()
		_, err := l.Conn.Read(next)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			l.mu.Lock()
			defer l.mu.Unlock()
			if l.taken {
				return errTaken
			}
			return errSilent
		}
		if err != nil {
			return err
		}
		if next[0] != sign {
			return errors.New(`usblink: serve speaks before a request`)
		}
		if _, err := l.Conn.Write(next); err != nil {
			return err
		}
	}
}

// take ends the watch for a request and returns whether serve is still there.
func (l *link) take() bool {
	l.mu.Lock()
	l.taken = true
	l.SetReadDeadline(time.Now())
	l.mu.Unlock()
	if err := <-l.ended; !errors.Is(err, errTaken) {
		return false
	}
	return l.SetDeadline(time.Time{}) == nil
}

// Read leaves out the signs of life that serve sent before it saw the request.
func (l *link) Read(p []byte) (int, error) {
	for {
		n, err := l.Conn.Read(p)
		if l.answered || n == 0 {
			return n, err
		}
		answer := bytes.TrimLeft(p[:n], string(sign))
		if len(answer) > 0 {
			l.answered = true
			return copy(p, answer), err
		}
		if err != nil {
			return 0, err
		}
	}
}

func (l *link) Close() error {
	l.phone.mu.Lock()
	delete(l.phone.links, l)
	l.phone.mu.Unlock()
	return l.Conn.Close()
}

// readGreeting returns the computer's name for a connection of serve, and an
// error for that of any other program. It reads no further than the greeting, as
// what follows is for the watch over the connection.
func readGreeting(conn net.Conn) (name string, err error) {
	conn.SetReadDeadline(time.Now().Add(patience))
	line := make([]byte, 0, maxGreeting)
	for !bytes.HasSuffix(line, []byte{'\n'}) {
		if len(line) == maxGreeting {
			return ``, errors.New(`usblink: the greeting has no end`)
		}
		if _, err := io.ReadFull(conn, line[len(line):len(line)+1]); err != nil {
			return ``, err
		}
		line = line[:len(line)+1]
	}
	name, ok := strings.CutPrefix(string(line), greeting)
	if !ok {
		return ``, errors.New(`usblink: the connection is not one of serve`)
	}
	name = strings.Map(func(c rune) rune {
		if !unicode.IsPrint(c) {
			return -1
		}
		return c
	}, strings.ToValidUTF8(name, ``))
	return name, conn.SetReadDeadline(time.Time{})
}
