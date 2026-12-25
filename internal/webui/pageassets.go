package webui

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// PageAssets are the Go programs in the one-file page, by their name, and the
// JavaScript that starts them.
type PageAssets struct {
	Loader  string                `json:"loader"`
	Modules map[string]PageModule `json:"modules"`
}

type PageModule struct {
	Wasm   []byte `json:"wasm"` // gzip-compressed
	Worker string `json:"worker"`
}

// ReadPageAssets takes the programs out of a page that the command standalone
// wrote, so that an app that has the page needs no second copy of them.
func ReadPageAssets(page []byte) (assets PageAssets, err error) {
	_, after, ok := bytes.Cut(page, []byte(`const offlineAssets = `))
	if !ok {
		return assets, errors.New(`the page has no programs of serve in it`)
	}
	if err := json.NewDecoder(bytes.NewReader(after)).Decode(&assets); err != nil {
		return assets, fmt.Errorf(`the programs in the page cannot be read: %w`, err)
	}
	return assets, nil
}
