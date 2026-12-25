//go:build !serve_debug

package main

import (
	"html/template"
	"net/http"

	"github.com/spf13/pflag"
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

func (*debugFeatures) debugServe(http.Handler) {}

func (*debugFeatures) debugPage() any { return nil }

func (*debugFeatures) worker(script []byte) http.HandlerFunc {
	return serveStatic(`text/javascript`, script)
}
