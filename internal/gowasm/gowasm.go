// Package gowasm builds the Go programs that run in the browser.
package gowasm

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Go is the command of the Go toolchain: $GO as in the Makefile, or plain go.
func Go() string { return cmp.Or(os.Getenv(`GO`), `go`) }

// Build builds the package pkg into the file out. tags is a list as the go
// command takes it.
func Build(out, pkg, tags string) error {
	c := exec.Command(Go(), `build`, `-trimpath`, `-ldflags=-s -w`, `-tags=`+tags, `-o`, out, pkg)
	c.Env = append(os.Environ(), `GOOS=js`, `GOARCH=wasm`, `CGO_ENABLED=0`)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	return c.Run()
}

// Loader returns the JavaScript that starts such a program. It belongs to the
// toolchain that built it.
func Loader() ([]byte, error) {
	root, err := Output(`env`, `GOROOT`)
	if err != nil {
		return nil, err
	}
	src, err := os.ReadFile(filepath.Join(root, `lib`, `wasm`, `wasm_exec.js`))
	if err != nil {
		return os.ReadFile(filepath.Join(root, `misc`, `wasm`, `wasm_exec.js`))
	}
	return src, nil
}

// Output runs the go command and returns the line that it prints.
func Output(args ...string) (string, error) {
	c := exec.Command(Go(), args...)
	c.Stderr = os.Stderr
	out, err := c.Output()
	return strings.TrimSpace(string(out)), err
}
