package usblink

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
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

	mu    sync.Mutex
	links int // connections of serve, waiting or in use
	name  string
}

// link is a connection of serve. It counts until it is closed.
type link struct {
	net.Conn
	phone *Phone
	ended chan error // gets the end of the read that watches it
	close sync.Once
}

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
	}
	p.transport = &http.Transport{DialContext: p.dial, MaxIdleConnsPerHost: idle}
	p.server = &http.Server{
		ReadHeaderTimeout: patience,
		Handler: http.StripPrefix(secret, &httputil.ReverseProxy{
			// the name is never looked up, as dial connects to nothing else
			Rewrite:   func(r *httputil.ProxyRequest) { r.SetURL(&url.URL{Scheme: `http`, Host: `localhost`}) },
			Transport: p.transport,
			ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
				http.Error(w, `the cable: `+err.Error(), http.StatusBadGateway)
			},
		}),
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
	if p.links == 0 {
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
	p.mu.Lock()
	p.links++
	p.name = name
	p.mu.Unlock()
	l := &link{Conn: conn, phone: p, ended: make(chan error, 1)}

	// serve says nothing before a request, so a read that ends tells that the
	// cable was unplugged
	gone := make(chan struct{})
	go func() {
		_, err := conn.Read(make([]byte, 1))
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
			l.SetReadDeadline(time.Now())
			if err := <-l.ended; !errors.Is(err, os.ErrDeadlineExceeded) {
				l.Close()
				continue
			}
			l.SetReadDeadline(time.Time{})
			return l, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-p.done:
			return nil, net.ErrClosed
		}
	}
}

func (l *link) Close() error {
	l.close.Do(func() {
		l.phone.mu.Lock()
		l.phone.links--
		l.phone.mu.Unlock()
	})
	return l.Conn.Close()
}

// readGreeting returns the computer's name for a connection of serve, and an
// error for that of any other program.
func readGreeting(conn net.Conn) (name string, err error) {
	conn.SetReadDeadline(time.Now().Add(patience))
	from := bufio.NewReaderSize(conn, maxGreeting)
	line, err := from.ReadSlice('\n')
	if err != nil {
		return ``, err
	}
	name, ok := strings.CutPrefix(string(line), greeting)
	if !ok || from.Buffered() > 0 {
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
