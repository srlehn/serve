package usblink

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// muxer stands in for usbmuxd with a phone on the cable, whose ports are those
// of this computer.
type muxer struct {
	net.Listener
	mu        sync.Mutex
	unplugged bool
	conns     []net.Conn
	stuck     sync.RWMutex // held while nothing goes through the cable
}

// carry copies what one end sends, unless the cable is stuck.
func (m *muxer) carry(to, from net.Conn) {
	data := make([]byte, 32<<10)
	for {
		n, err := from.Read(data)
		m.stuck.RLock()
		if n > 0 {
			_, werr := to.Write(data[:n])
			err = errors.Join(err, werr)
		}
		m.stuck.RUnlock()
		if err != nil {
			return
		}
	}
}

func startMuxer(t *testing.T, socket string) *muxer {
	t.Helper()
	ln, err := net.Listen(`unix`, socket)
	if err != nil {
		t.Fatal(err)
	}
	m := &muxer{Listener: ln}
	t.Cleanup(func() { ln.Close(); m.plug(false) })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go m.serve(conn)
		}
	}()
	return m
}

// plug plugs the phone in or out, which ends its connections.
func (m *muxer) plug(in bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.unplugged = !in
	for _, conn := range m.conns {
		conn.Close()
	}
	m.conns = nil
}

func (m *muxer) serve(conn net.Conn) {
	defer conn.Close()
	header := make([]byte, muxHeaderLen)
	if _, err := io.ReadFull(conn, header); err != nil {
		return
	}
	body := make([]byte, binary.LittleEndian.Uint32(header)-muxHeaderLen)
	if _, err := io.ReadFull(conn, body); err != nil {
		return
	}
	request, err := parsePlist(body)
	if err != nil {
		return
	}
	answer := func(entries string) {
		body := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>` + entries + `</dict>
</plist>
`
		binary.LittleEndian.PutUint32(header, uint32(muxHeaderLen+len(body)))
		conn.Write(append(header, body...))
	}
	m.mu.Lock()
	unplugged := m.unplugged
	m.mu.Unlock()
	switch request[`MessageType`] {
	case `ListDevices`:
		device := func(id int, connection string) string {
			return fmt.Sprintf(`
	<dict>
		<key>DeviceID</key><integer>%d</integer>
		<key>MessageType</key><string>Attached</string>
		<key>Properties</key>
		<dict>
			<key>ConnectionSpeed</key><integer>480000000</integer>
			<key>ConnectionType</key><string>%s</string>
			<key>EscapedFullServiceName</key><data>AAAA</data>
			<key>LocationID</key><integer>18446744073709551615</integer>
		</dict>
	</dict>`, id, connection)
		}
		list := device(3, `Network`)
		if !unplugged {
			list += device(7, `USB`)
		}
		answer(`<key>DeviceList</key><array>` + list + `</array>`)
	case `Connect`:
		port := request[`PortNumber`].(int)
		port = port>>8 | port&0xff<<8
		phone, err := net.Dial(`tcp`, net.JoinHostPort(`127.0.0.1`, strconv.Itoa(port)))
		if err != nil || unplugged || request[`DeviceID`] != 7 {
			answer(`<key>MessageType</key><string>Result</string><key>Number</key><integer>3</integer>`)
			return
		}
		defer phone.Close()
		m.mu.Lock()
		if m.unplugged { // since the look above
			m.mu.Unlock()
			return
		}
		m.conns = append(m.conns, conn, phone)
		m.mu.Unlock()
		answer(`<key>MessageType</key><string>Result</string><key>Number</key><integer>0</integer>`)
		go func() {
			m.carry(phone, conn)
			phone.Close()
		}()
		m.carry(conn, phone)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen(`tcp4`, `127.0.0.1:0`)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func startPhone(t *testing.T, port int) *Phone {
	t.Helper()
	phone, err := newPhone(port)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(phone.Close)
	return phone
}

// waitFor waits until the phone sees serve on the cable, or no longer.
func waitFor(t *testing.T, phone *Phone, want bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		name, ok := phone.Computer()
		if ok == want {
			if ok && name != `the desk` {
				t.Fatalf("the computer is %q", name)
			}
			return
		}
		if time.Now().After(end) {
			t.Fatalf("serve is on the cable: %t, want %t", ok, want)
		}
	}
}

// echo posts data to an address and wants it back.
func echo(client *http.Client, address string, data []byte) error {
	resp, err := client.Post(address, `application/octet-stream`, bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if from := resp.Header.Get(`From`); resp.StatusCode != http.StatusOK || from != `usb /run/join?a=b` || !bytes.Equal(got, data) {
		return fmt.Errorf("%s with %d bytes from %q, want %d", resp.Status, len(got), from, len(data))
	}
	return nil
}

func TestCable(t *testing.T) {
	socket, port := filepath.Join(t.TempDir(), `mux`), freePort(t)
	ln := listen(&listener{socket: socket, port: port, name: `the desk`, logger: log.New(io.Discard, ``, 0), retry: 20 * time.Millisecond})
	server := &http.Server{ReadHeaderTimeout: 50 * time.Millisecond, Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set(`From`, req.RemoteAddr+` `+req.URL.String())
		data, _ := io.ReadAll(req.Body)
		w.Write(data)
	})}
	go server.Serve(ln)
	defer server.Close()

	phone := startPhone(t, port)
	fails := func(when string) {
		t.Helper()
		start := time.Now()
		resp, err := http.Get(phone.URL() + `/`)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if took := time.Since(start); resp.StatusCode != http.StatusBadGateway || took > patience/2 {
			t.Errorf("a request %s: %s after %v", when, resp.Status, took)
		}
	}
	fails(`without a cable`)

	// usbmuxd may start with the first phone, long after serve
	mux := startMuxer(t, socket)
	waitFor(t, phone, true)
	// a connection waits for longer than the server gives a request
	time.Sleep(100 * time.Millisecond)
	var group sync.WaitGroup
	for i := range 3 * idle {
		group.Go(func() {
			client := &http.Client{Transport: &http.Transport{}}
			defer client.CloseIdleConnections()
			data := make([]byte, i*100_000)
			rand.NewChaCha8([32]byte{byte(i)}).Read(data)
			for range 3 {
				if err := echo(client, phone.URL()+`/run/join?a=b`, data); err != nil {
					t.Errorf("request %d: %v", i, err)
				}
			}
		})
	}
	group.Wait()

	mux.plug(false)
	waitFor(t, phone, false)
	fails(`with the cable unplugged`)
	mux.plug(true)
	waitFor(t, phone, true)
	if err := echo(http.DefaultClient, phone.URL()+`/run/join?a=b`, []byte(`plugged in`)); err != nil {
		t.Error(err)
	}

	// the app goes to the background and comes back
	before := phone.URL()
	phone.Close()
	phone.Close()
	phone = startPhone(t, port)
	waitFor(t, phone, true)
	if err := echo(http.DefaultClient, phone.URL()+`/run/join?a=b`, []byte(`back`)); err != nil || phone.URL() == before {
		t.Errorf("%v, URL %s after %s", err, phone.URL(), before)
	}

	server.Close()
	waitFor(t, phone, false)
	fails(`after the end of serve`)
}

// A cable can carry nothing any more without an end of its connections. The
// requests under way fail then, and new ones do so at once, until it goes on.
func TestSilentCable(t *testing.T) {
	socket, port := filepath.Join(t.TempDir(), `mux`), freePort(t)
	var logged syncBuffer
	ln := listen(&listener{socket: socket, port: port, name: `the desk`, logger: log.New(&logged, ``, 0), retry: 20 * time.Millisecond})
	begun, release := make(chan struct{}, 1), make(chan struct{})
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == `/run/step` { // answers once there is something to tell
			begun <- struct{}{}
			<-release
		}
	})}
	go server.Serve(ln)
	defer server.Close()
	defer close(release)
	mux := startMuxer(t, socket)
	phone := startPhone(t, port)
	waitFor(t, phone, true)

	get := func(path string) (int, time.Duration) {
		start := time.Now()
		resp, err := http.Get(phone.URL() + path)
		if err != nil {
			t.Error(err)
			return 0, 0
		}
		resp.Body.Close()
		return resp.StatusCode, time.Since(start)
	}
	// connections that wait for longer than either end is patient stay
	time.Sleep(pause + patience + pause/2)
	if status, _ := get(`/`); status != http.StatusOK {
		t.Fatalf("status %d after a long wait", status)
	}
	if logged := logged.String(); strings.Contains(logged, `silent`) {
		t.Errorf("a working cable is called silent: %q", logged)
	}

	ended := make(chan int, 1)
	go func() {
		status, _ := get(`/run/step`)
		ended <- status
	}()
	<-begun
	mux.stuck.Lock()
	from := time.Now()
	select {
	case status := <-ended:
		if status != http.StatusBadGateway {
			t.Errorf("the request under way ended with %d", status)
		}
		t.Logf("noticed after %v", time.Since(from))
	case <-time.After(2 * (pause + patience)):
		t.Error("the request under way still waits")
	}
	waitFor(t, phone, false)
	if status, took := get(`/`); status != http.StatusBadGateway || took > patience/2 {
		t.Errorf("a request on a silent cable: %d after %v", status, took)
	}
	// serve notices by itself, about when the phone does
	for end := time.Now().Add(pause + patience); !strings.Contains(logged.String(), `usb: the phone fell silent on the cable`); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Errorf("serve logged %q", logged.String())
			break
		}
	}
	mux.stuck.Unlock()
	waitFor(t, phone, true)
	if status, _ := get(`/`); status != http.StatusOK {
		t.Errorf("status %d once the cable carries again", status)
	}
}

// syncBuffer takes a log while a test reads it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// Other apps on the phone can connect to its ports. None gets to serve through
// them, or takes a request in its place, and nothing they send does harm.
func TestStrangersOnThePhone(t *testing.T) {
	port := freePort(t)
	phone := startPhone(t, port)
	for _, line := range []string{
		"\n", "GET / HTTP/1.1\r\n\r\n", "serve-usb 1 desk\n", "serve-usb 2 desk\nHTTP/1.1 200 OK\r\n\r\n",
		greeting + strings.Repeat(`x`, 2*maxGreeting) + "\n", strings.Repeat("\xff\x00", 5000),
	} {
		conn, err := net.Dial(`tcp`, net.JoinHostPort(`127.0.0.1`, strconv.Itoa(port)))
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(conn, line)
		conn.SetReadDeadline(time.Now().Add(2 * patience))
		if n, err := conn.Read(make([]byte, 1)); n > 0 || err == nil {
			t.Errorf("%.40q got an answer", line)
		}
		conn.Close()
		if name, ok := phone.Computer(); ok {
			t.Errorf("%.40q passes for serve on %q", line, name)
		}
	}

	// serve's own line, with a name that is none
	conn, err := net.Dial(`tcp`, net.JoinHostPort(`127.0.0.1`, strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, greeting+"the\x1b\xff\x00 desk\n")
	waitFor(t, phone, true)
	base := phone.URL()[:strings.LastIndex(phone.URL(), `/`)]
	for _, path := range []string{`/`, `/run/`, `/` + strings.Repeat(`A`, 26) + `/run/`} {
		resp, err := http.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s without the secret: %s", path, resp.Status)
		}
	}
	if _, ok := phone.Computer(); !ok {
		t.Error(`a request without the secret took the connection`)
	}
}

// The greeting and the first sign of life can come as one, as the cable joins
// what serve writes.
func TestGreetingWithSign(t *testing.T) {
	port := freePort(t)
	phone := startPhone(t, port)
	conn, err := net.Dial(`tcp`, net.JoinHostPort(`127.0.0.1`, strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, greeting+"the desk\n"+string(sign))
	conn.SetReadDeadline(time.Now().Add(patience))
	answer := make([]byte, 1)
	if _, err := io.ReadFull(conn, answer); err != nil || answer[0] != sign {
		t.Errorf("the phone answers %q, %v", answer, err)
	}
	waitFor(t, phone, true)
}

func TestAnswersOfUsbmuxd(t *testing.T) {
	for name, answer := range map[string]string{
		`empty`:     ``,
		`no plist`:  `hello`,
		`cut`:       `<plist><dict><key>DeviceList</key><array><dict>`,
		`an array`:  `<plist><array><integer>1</integer></array></plist>`,
		`too deep`:  `<plist>` + strings.Repeat(`<dict><key>a</key>`, 1000),
		`bad types`: `<plist><dict><key>DeviceList</key><array><string>a</string><dict><key>DeviceID</key><string>7</string><key>Properties</key><array/></dict><integer>x</integer></array><key>Number</key><true/></dict></plist>`,
	} {
		t.Run(name, func(t *testing.T) {
			socket := filepath.Join(t.TempDir(), `mux`)
			ln, err := net.Listen(`unix`, socket)
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			go func() {
				for {
					conn, err := ln.Accept()
					if err != nil {
						return
					}
					header := make([]byte, muxHeaderLen)
					io.ReadFull(conn, header)
					io.CopyN(io.Discard, conn, int64(binary.LittleEndian.Uint32(header))-muxHeaderLen)
					binary.LittleEndian.PutUint32(header, uint32(muxHeaderLen+len(answer)))
					conn.Write(append(header, answer...))
					conn.Close()
				}
			}()
			if ids, _ := devices(context.Background(), socket); len(ids) > 0 {
				t.Errorf("devices %v", ids)
			}
			if conn, err := connect(context.Background(), socket, 7, Port); err == nil {
				conn.Close()
				t.Error(`it passes for a connection`)
			}
		})
	}
}
