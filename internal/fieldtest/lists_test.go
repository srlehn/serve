package fieldtest

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLists(t *testing.T) {
	dir := t.TempDir()
	var logged bytes.Buffer
	handler := Lists(dir, log.New(&logged, ``, 0))
	ask := func(want int) string {
		t.Helper()
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest(http.MethodGet, ListsPath, nil))
		if rec.Code != want {
			t.Fatalf("status %d, want %d: %s", rec.Code, want, rec.Body)
		}
		return rec.Body.String()
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ask(http.StatusNotFound)

	write(`phone-2.json`, testRunScript)
	write(`broken.json`, `{"runs": [`)
	write(`two words.json`, testRunScript)
	write(`notes.txt`, `not a list`)
	var got struct {
		Lists []struct {
			Name   string
			Script json.RawMessage
		}
	}
	if err := json.Unmarshal([]byte(ask(http.StatusOK)), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Lists) != 1 || got.Lists[0].Name != `phone-2` {
		t.Fatalf("lists: %+v", got.Lists)
	}
	if plans, err := parseRunScript(got.Lists[0].Script); err != nil || len(plans) != 3 {
		t.Errorf("the script arrives with %d runs, %v", len(plans), err)
	}
	for _, name := range []string{`broken.json`, `two words.json`} {
		if !strings.Contains(logged.String(), name) {
			t.Errorf("the log does not tell that %s is left out: %s", name, logged.String())
		}
	}

	write(`large.json`, `"`+strings.Repeat(`x`, maxLists)+`"`)
	ask(http.StatusInternalServerError)
}
