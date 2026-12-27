package webui

import (
	"bytes"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWithoutAddresses(t *testing.T) {
	for text, want := range map[string]string{
		`read tcp 192.168.2.10:8443->192.168.2.24:63928: i/o timeout`:                         `read tcp (address)->(address): i/o timeout`,
		`http: TLS handshake error from [fe80::1c2d:3ff:fe4e:5f60%wlan0]:63928: EOF`:          `http: TLS handshake error from (address): EOF`,
		`no route to 192.168.2.24, fe80::1c2d:3ff:fe4e:5f60%en0.8000 or 2001:db8:1:2:3:4:5:6`: `no route to (address), (address).8000 or (address)`,
		`peer a4:83:e7:01:02:03 left`:                                   `peer (address) left`,
		`at 23:02:52 frame 12:3 std::decode 0.58, Chrome/130.0.6723.58`: `at 23:02:52 frame 12:3 std::decode 0.58, Chrome/130.0.6723.58`,
		`open /srv/notes 10:30 v1.2.3.4: no such file`:                  `open /srv/notes 10:30 v1.2.3.4: no such file`,
	} {
		if got := WithoutAddresses(text); got != want {
			t.Errorf("%s: %s", text, got)
		}
	}
}

func TestRequestErrorHidesClient(t *testing.T) {
	var logged bytes.Buffer
	answer := httptest.NewRecorder()
	err := &net.OpError{Op: `read`, Net: `tcp`, Addr: &net.TCPAddr{IP: net.IPv4(192, 168, 2, 24), Port: 63928}, Err: errors.New(`gone`)}
	RequestError(log.New(&logged, ``, 0), answer, httptest.NewRequest(http.MethodGet, `/a`, nil), http.StatusBadRequest, `no`, err)
	if got := logged.String(); !strings.Contains(got, `gone`) || strings.Contains(got, `192.168`) {
		t.Errorf("logged %s", got)
	}
}

// The server of the standard library writes the address of each client whose
// secure connection fails.
func TestErrorLogHidesClient(t *testing.T) {
	lines := make(chan string, 4)
	ts := httptest.NewUnstartedServer(http.NotFoundHandler())
	ts.Config.ErrorLog = ErrorLog(log.New(lineWriter(lines), ``, 0))
	ts.StartTLS()
	defer ts.Close()
	conn, err := net.Dial(`tcp`, ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, "no handshake at all\r\n\r\n")
	select {
	case line := <-lines:
		if !strings.Contains(line, `TLS handshake error from (address)`) || strings.Contains(line, `127.0.0.1`) {
			t.Errorf("logged %s", line)
		}
	case <-time.After(10 * time.Second):
		t.Error(`nothing logged`)
	}
}

type lineWriter chan string

func (w lineWriter) Write(line []byte) (int, error) {
	w <- string(line)
	return len(line), nil
}
