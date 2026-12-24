//go:build generate

// Builds the browser-side decoders, wasm/qrstream.wasm and
// wasm/jabstream.wasm, and copies the JS loader that belongs to the
// toolchain, wasm/wasm_exec.js. Run from the repo root via go generate.
//
// Deliberately uses the regular Go toolchain, NOT TinyGo. TinyGo's
// smaller binary is tempting, but its GC never runs finalizers
// (runtime.SetFinalizer is a no-op), and syscall/js releases JS
// handles only from a finalizer - so the worker would keep the buffer
// of every camera frame passed into the wasm, until the browser ends
// the page in the middle of a transfer. Do not switch to TinyGo unless
// its GC runs finalizers or the shims stop passing fresh JS objects per
// frame.
package main

import (
	"fmt"
	"os"

	"github.com/srlehn/serve/internal/gowasm"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "wasm/generate:", err)
		os.Exit(1)
	}
}

func run() error {
	mode := `all`
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	switch mode {
	case `all`, `qr`, `jab`, `loader`:
	default:
		return fmt.Errorf(`unknown wasm generation target %q`, mode)
	}
	if mode == `all` || mode == `qr` {
		if err := build(`wasm/qrstream.wasm`, `./wasm/qrshim`, ``); err != nil {
			return err
		}
	}
	if mode == `all` || mode == `jab` {
		if err := build(`wasm/jabstream.wasm`, `./wasm/jabshim`, jabTags); err != nil {
			return err
		}
	}
	loader, err := gowasm.Loader()
	if err != nil {
		return err
	}
	return os.WriteFile(`wasm/wasm_exec.js`, loader, 0o644)
}

func build(out, pkg, tags string) error {
	if err := gowasm.Build(out, pkg, tags); err != nil {
		return err
	}
	fi, err := os.Stat(out)
	if err != nil {
		return err
	}
	fmt.Printf("built %s with %s: %d bytes\n", out, gowasm.Go(), fi.Size())
	return nil
}
