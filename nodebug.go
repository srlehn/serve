//go:build !serve_debug

package main

import (
	"html/template"
	"net/http"
	"time"

	"github.com/spf13/pflag"
	"github.com/srlehn/serve/jabstream"
)

// debugFeatures has nothing in a build without the serve_debug tag, so
// that no flag, address or part of the page of theirs exists in it.
// debug.go has them.
type debugFeatures struct{}

func debugFlags(*pflag.FlagSet) func(*server) error {
	return func(*server) error { return nil }
}

func debugTemplates(t *template.Template) (*template.Template, error) { return t, nil }

func (*debugFeatures) debugRoutes(*http.ServeMux) {}

func (*debugFeatures) debugPage() any { return nil }

func (*debugFeatures) worker(script []byte) http.HandlerFunc {
	return serveStatic(`text/javascript`, script)
}

type streamWatch struct{}

func (*debugFeatures) watch(int64, string, *jabstream.Stream, *jabstream.Sender, bool) streamWatch {
	return streamWatch{}
}

func (streamWatch) sent(uint64, []int, time.Time) {}
func (streamWatch) close()                        {}
