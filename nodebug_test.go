//go:build !serve_debug

package main

import (
	"strings"
	"testing"
)

func TestDebugFlagsNeedTheTag(t *testing.T) {
	for _, flag := range []string{`browser-log`, `store-frames`, `decoder-diag`, `run-script`, `run-lists`} {
		var output strings.Builder
		if code := runCLI([]string{`webui`, `--` + flag}, &output); code != 1 || !strings.Contains(output.String(), `unknown flag: --`+flag) {
			t.Errorf("--%s: exit code %d, output %q", flag, code, output.String())
		}
	}
}
