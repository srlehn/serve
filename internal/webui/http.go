package webui

import (
	"log"
	"net/http"
	"net/url"
	"strings"
)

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
		logger.Printf("request method=%q path=%q status=%d error=%q", req.Method, req.URL.Path, status, err.Error())
	}
	http.Error(w, message, status)
}
