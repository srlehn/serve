package fieldtest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/srlehn/serve/internal/webui"
)

// ListsPath is where an app gets the scripts of runs that it leads itself
// later, away from serve.
const ListsPath = `/run/lists`

const maxLists = 1 << 20 // bytes of all scripts together

// Lists offers the scripts in dir, each file NAME.json as the list NAME. They
// are read for each request, so that a new one needs no restart. What a script
// asks for is judged by the app, whose version of this package runs it.
func Lists(dir string, logger *log.Logger) http.HandlerFunc {
	type list struct {
		Name   string          `json:"name"`
		Script json.RawMessage `json:"script"`
	}
	read := func() (lists []list, err error) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		left := maxLists
		for _, entry := range entries {
			name, isScript := strings.CutSuffix(entry.Name(), `.json`)
			if !isScript {
				continue
			}
			if !validRunName(name) {
				logger.Printf(`list %q left out: %v`, entry.Name(), errRunName)
				continue
			}
			script, err := readAtMost(filepath.Join(dir, entry.Name()), left)
			if err != nil {
				return nil, err
			}
			if !json.Valid(script) {
				logger.Printf(`list %q left out: it is not JSON`, entry.Name())
				continue
			}
			left -= len(script)
			lists = append(lists, list{name, script})
		}
		return lists, nil
	}
	return func(w http.ResponseWriter, req *http.Request) {
		lists, err := read()
		if err != nil {
			webui.RequestError(logger, w, req, http.StatusInternalServerError, `the lists cannot be read`, err)
			return
		}
		if len(lists) == 0 {
			http.NotFound(w, req)
			return
		}
		w.Header().Set(`Content-Type`, `application/json`)
		w.Header().Set(`Cache-Control`, `no-store`)
		json.NewEncoder(w).Encode(map[string]any{`lists`: lists})
	}
}

func readAtMost(path string, size int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(size)+1))
	if err == nil && len(data) > size {
		err = fmt.Errorf(`the lists have more than %d bytes`, maxLists)
	}
	return data, err
}

var errRunName = errors.New(`a name needs letters, digits, "-", "_" or "."`)

func validRunName(name string) bool {
	return name != `` && strings.Trim(name, `abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.`) == ``
}
