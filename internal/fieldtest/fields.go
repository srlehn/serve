package fieldtest

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"unicode"
)

// fields are the names that are stored of what a device reports, as the device
// may be anybody's. A name with fields of its own has an object, whose others are
// left out too. One with nil is stored as it is.
type fields map[string]fields

var (
	recordFields = fields{
		`step`: nil, `frame`: nil, `file_id`: nil, `seq`: nil, `seqs`: nil, `outcome`: nil, `by`: nil,
		`capture_ms`: nil, `decode_start_ms`: nil, `decode_ms`: nil, `refresh_ms`: nil, `phase`: nil, `camera_gap_ms`: nil,
		`busy`: nil, `in_flight`: nil, `late`: nil, `replaced`: nil, `mistimed`: nil, `shaking`: nil,
		`width`: nil, `height`: nil, `exposure_us`: nil, `iso`: nil, `brightness`: nil, `wb`: nil, `lens`: nil, `focus_diopters`: nil, `zoom`: nil, `adjusting`: nil,
		`heat`: nil, `decoder`: nil,
	}
	joinFields = fields{
		`app`: nil, `variant`: nil, `version`: nil, `decoder`: nil,
		`device`: nil, `model`: nil, `soc`: nil, `ios`: nil, `android`: nil, `cores`: nil, `screen`: nil, `pixel_ratio`: nil, `hz`: nil,
		`camera`:   {`facing`: nil, `lens`: nil, `width`: nil, `height`: nil, `fps`: nil, `zoom`: nil, `level`: nil, `manual`: nil, `clock`: nil},
		`settings`: nil, `captures`: nil, `marked_tests`: nil,
	}
	readyFields = fields{
		`run`: nil, `step`: nil, `in_use`: nil, `refused`: nil, `from_ms`: nil,
		`heat`: nil, `low_power`: nil, `battery`: nil, `same_device`: nil,
		// colors_changed does not say by what, as an aid for the eyes tells of
		// the person
		`screen_brightness`: nil, `auto_brightness`: nil, `night_filter`: nil, `colors_changed`: nil,
	}
	resultFields = fields{
		`run`: nil, `step`: nil, `records`: nil, `frames`: nil, `camera_frames`: nil,
		`app`: {`cpu_ms`: nil, `memory_left_mb`: nil, `web_page`: nil},
	}
	framesFields = fields{`run`: nil, `frames`: nil}
)

// keep returns an object without the names that are not in f, and those names,
// below under.
func (f fields) keep(object json.RawMessage, under string) (kept json.RawMessage, left []string) {
	var values map[string]json.RawMessage
	if json.Unmarshal(object, &values) != nil || values == nil {
		return json.RawMessage(`null`), []string{strings.TrimSuffix(under, `.`)}
	}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		inner, ok := f[name]
		switch {
		case !ok:
			delete(values, name)
			left = append(left, under+name)
		case inner != nil && string(values[name]) != `null`:
			var more []string
			values[name], more = inner.keep(values[name], under+name+`.`)
			left = append(left, more...)
		}
	}
	kept, err := json.Marshal(values)
	if err != nil {
		return json.RawMessage(`null`), left
	}
	return kept, left
}

// maxLeftOut bounds what a device can put into the log with made-up names.
const maxLeftOut = 100

// keep is that of f. It logs each name that it leaves out once, so that whoever
// adds a value to a report notices that the list lacks it.
func (d *Diag) keep(f fields, what string, object json.RawMessage) json.RawMessage {
	kept, left := f.keep(object, ``)
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, name := range left {
		name = what + ` ` + name[:min(len(name), 64)]
		if d.leftOut[name] || len(d.leftOut) == maxLeftOut {
			continue
		}
		d.leftOut[name] = true
		d.logger.Printf(`not stored, as it is not in the list of what a device may report: %q`, name)
	}
	return kept
}

// browserName returns the browser and the system that a user agent names, each
// with its main version only: the rest can make a device one of few.
func browserName(agent string) string {
	version := func(after string) string {
		if end := strings.IndexFunc(after, func(r rune) bool { return !unicode.IsDigit(r) }); end >= 0 {
			after = after[:end]
		}
		return after[:min(len(after), 4)]
	}
	find := func(names ...string) string {
		for _, name := range names {
			if _, after, ok := strings.Cut(agent, name); ok {
				return strings.TrimSpace(name + version(after))
			}
		}
		return `other`
	}
	// many name others that they are like, so the order counts
	browser := find(`JABCode/`, `SamsungBrowser/`, `EdgA/`, `EdgiOS/`, `Edg/`, `OPR/`, `FxiOS/`, `CriOS/`, `Firefox/`, `Chrome/`, `Version/`)
	if version, ok := strings.CutPrefix(browser, `Version/`); ok {
		browser = `Safari/` + version
	}
	system := find(`iPhone OS `, `CPU OS `, `Android `, `Windows NT `, `Mac OS X `, `Darwin/`, `CrOS `, `Linux`)
	return browser + `, ` + strings.Replace(system, `CPU OS`, `iPad OS`, 1)
}
