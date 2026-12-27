package fieldtest

import (
	"errors"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/srlehn/serve/internal/webui"
)

const (
	LogPath      = `/log`
	maxClientLog = 16 << 10
)

// ClientLog returns the handler of LogPath, which logs the messages of a page
// or an app.
func ClientLog(logger *log.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost {
			webui.MethodNotAllowed(w, http.MethodPost)
			return
		}
		if !webui.SameOrigin(req) {
			http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxClientLog))
		if err != nil {
			status := http.StatusBadRequest
			message := `could not read browser log`
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				status = http.StatusRequestEntityTooLarge
				message = `browser log is too large`
			}
			webui.RequestError(logger, w, req, status, message, err)
			return
		}
		// An app sends several messages at once, each on its line. Quoted, none
		// of them can pass for a line of serve. Errors in them can name the
		// addresses of a connection.
		for message := range strings.Lines(webui.WithoutAddresses(string(body))) {
			if message = strings.TrimSpace(message); message != `` {
				logger.Printf("browser message=%q", message)
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
