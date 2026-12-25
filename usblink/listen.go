package usblink

import (
	"bufio"
	"context"
	"io"
	"log"
	"net"
	"os"
	"slices"
	"time"
)

// listener is the end of serve.
type listener struct {
	socket string // of usbmuxd
	port   int    // of the phone
	name   string // of the computer
	logger *log.Logger
	retry  time.Duration

	ctx   context.Context
	stop  context.CancelFunc
	conns chan net.Conn
}

// Listen returns a listener for http.Serve that accepts the requests of apps on
// the iPhones on this computer's cables. It looks for phones until it is closed,
// also while there is no usbmuxd, which some systems start with the first phone.
func Listen(logger *log.Logger) net.Listener {
	name, _ := os.Hostname()
	return listen(&listener{socket: usbmuxd, port: Port, name: name, logger: logger, retry: retry})
}

func listen(l *listener) net.Listener {
	l.ctx, l.stop = context.WithCancel(context.Background())
	l.conns = make(chan net.Conn)
	go l.run()
	return l
}

func (l *listener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.ctx.Done():
		return nil, net.ErrClosed
	}
}

func (l *listener) Close() error {
	l.stop()
	return nil
}

func (l *listener) Addr() net.Addr { return addr{} }

// addr is the address of either end.
type addr struct{}

func (addr) Network() string { return `usb` }
func (addr) String() string  { return `usb` }

// run looks after each phone on a cable.
func (l *listener) run() {
	phones := make(map[int]context.CancelFunc)
	for ; l.ctx.Err() == nil; sleep(l.ctx, l.retry) {
		found, _ := devices(l.ctx, l.socket)
		for id, stop := range phones {
			if !slices.Contains(found, id) {
				stop()
				delete(phones, id)
			}
		}
		for _, id := range found {
			if phones[id] == nil {
				ctx, stop := context.WithCancel(l.ctx)
				phones[id] = stop
				go l.phone(ctx, id)
			}
		}
	}
}

// phone keeps connections to a phone waiting for as long as an app there takes
// them.
func (l *listener) phone(ctx context.Context, id int) {
	waiting := make(chan struct{}, idle)
	reached := false
	for {
		select {
		case waiting <- struct{}{}:
		case <-ctx.Done():
			return
		}
		conn, err := connect(ctx, l.socket, id, l.port)
		if err != nil {
			reached = false
			sleep(ctx, l.retry)
			<-waiting
			continue
		}
		if !reached {
			reached = true
			l.logger.Print(`usb: an app on a phone reaches serve over the cable`)
		}
		go func() {
			if !l.offer(ctx, conn) {
				conn.Close()
				// an app that closes what it accepts is not asked in a hurry
				sleep(ctx, l.retry)
			}
			<-waiting
		}()
	}
}

// offer lets a connection wait for a request and then hands it to Accept. The
// server gets it no earlier, as it may limit how long a request takes to come.
func (l *listener) offer(ctx context.Context, conn net.Conn) bool {
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if _, err := io.WriteString(conn, greeting+l.name+"\n"); err != nil {
		return false
	}
	from := bufio.NewReader(conn)
	if _, err := from.Peek(1); err != nil || !stop() {
		return false
	}
	select {
	case l.conns <- &accepted{conn, from}:
		return true
	case <-ctx.Done():
		return false
	}
}

// accepted is a connection of which the first bytes were read already.
type accepted struct {
	net.Conn
	from *bufio.Reader
}

func (c *accepted) Read(p []byte) (int, error) { return c.from.Read(p) }
func (c *accepted) LocalAddr() net.Addr        { return addr{} }
func (c *accepted) RemoteAddr() net.Addr       { return addr{} }

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
