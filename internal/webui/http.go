package webui

import (
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// address takes IPv4, IPv6 and hardware addresses. The time of day has fewer
// parts than any of them.
var address = regexp.MustCompile(`(?:\b\d{1,3}(?:\.\d{1,3}){3}\b|\[[0-9A-Fa-f:.]+(?:%[^\]]*)?\])(?::\d+)?` +
	`|\b[0-9A-Fa-f]{1,4}(?::[0-9A-Fa-f]{1,4}){4,7}\b` +
	`|\b(?:[0-9A-Fa-f]{1,4}:)+(?::[0-9A-Fa-f]{1,4})+\b(?:%\w+)?`)

// WithoutAddresses returns a text of the log without the network addresses that
// errors of a connection name, as those of other people's devices are not kept.
func WithoutAddresses(text string) string { return address.ReplaceAllString(text, `(address)`) }

// ErrorLog returns the log of a server without the addresses of its clients.
func ErrorLog(logger *log.Logger) *log.Logger { return log.New(errorLog{logger}, ``, 0) }

type errorLog struct{ logger *log.Logger }

func (l errorLog) Write(line []byte) (int, error) {
	l.logger.Print(WithoutAddresses(string(line)))
	return len(line), nil
}

// MethodNotAllowed refuses a request whose method is none of methods.
func MethodNotAllowed(w http.ResponseWriter, methods ...string) {
	w.Header().Set(`Allow`, strings.Join(methods, `, `))
	http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
}

// SameOrigin reports whether a request comes from a page of the server it
// asks, or from no page at all.
func SameOrigin(req *http.Request) bool {
	origin := req.Header.Get(`Origin`)
	if origin == `` {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == `` {
		return false
	}
	scheme := `http`
	if req.TLS != nil {
		scheme = `https`
	}
	return u.Scheme == scheme && u.Host == req.Host
}

// RequestError answers with message, which is meant for the client, and logs
// err, if there is one.
func RequestError(logger *log.Logger, w http.ResponseWriter, req *http.Request, status int, message string, err error) {
	if err != nil {
		logger.Printf("request method=%q path=%q status=%d error=%q", req.Method, req.URL.Path, status, WithoutAddresses(err.Error()))
	}
	http.Error(w, message, status)
}
