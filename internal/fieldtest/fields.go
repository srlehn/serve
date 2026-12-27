package fieldtest

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"unicode"
)

// fields are the names that are stored of what a device reports, as the device
// may be anybody's. A name with fields of its own has an object, or an array of
// them. One with nil has anything else, which is stored as it is.
type fields map[string]fields

// settingFields returns the settings that a phone can offer, each with what is
// told of it, and more.
func settingFields(each, more fields) fields {
	all := maps.Clone(more)
	for _, name := range []string{
		`in_flight`, `route`, `pick_frames`, `motion_gate`, `decode_side`, `follow_display`,
		`camera_width`, `camera_fps`, `zoom`, `focus`, `exposure_ms`, `white_balance`, `hdr`, `depth`,
	} {
		all[name] = each
	}
	return all
}

var (
	recordFields = fields{
		`step`: nil, `frame`: nil, `file_id`: nil, `seq`: nil, `seqs`: nil, `outcome`: nil, `by`: nil,
		`capture_ms`: nil, `decode_start_ms`: nil, `decode_ms`: nil, `refresh_ms`: nil, `phase`: nil, `camera_gap_ms`: nil,
		`busy`: nil, `in_flight`: nil, `late`: nil, `replaced`: nil, `mistimed`: nil, `shaking`: nil,
		`width`: nil, `height`: nil, `exposure_us`: nil, `iso`: nil, `brightness`: nil, `wb`: nil, `lens`: nil, `focus_diopters`: nil, `zoom`: nil, `adjusting`: nil,
		`heat`: nil,
		`decoder`: {
			`outcome`: nil, `source`: nil, `gpu`: nil, `gpu_ms`: nil, `gpu_error`: nil, `search_ms`: nil, `cut`: nil, `unsettled`: nil, `pooled_frames`: nil,
			`finders`: nil, `side`: nil, `module_px`: nil, `canvas_side`: nil, `whole`: nil, `colors`: nil, `ecc`: nil,
			`docked`:  {`position`: nil, `read`: nil, `patterns`: nil, `side`: nil},
			`palette`: nil, `palette_separation`: nil, `palette_disagreement`: nil,
			`checks`: nil, `failed_checks`: nil, `fixed_checked`: nil, `fixed_right`: nil,
		},
	}
	joinFields = fields{
		`app`: nil, `variant`: nil, `version`: nil, `decoder`: nil,
		`device`: nil, `model`: nil, `soc`: nil, `ios`: nil, `android`: nil, `cores`: nil, `screen`: nil, `pixel_ratio`: nil, `hz`: nil,
		`camera`:   {`facing`: nil, `lens`: nil, `width`: nil, `height`: nil, `fps`: nil, `zoom`: nil, `level`: nil, `manual`: nil, `clock`: nil},
		`settings`: settingFields(fields{`min`: nil, `max`: nil, `default`: nil, `values`: nil}, fields{}),
		`captures`: {`frames`: {`min`: nil, `max`: nil, `default`: nil}}, `marked_tests`: nil,
	}
	readyFields = fields{
		`run`: nil, `step`: nil, `from_ms`: nil,
		`in_use`:  settingFields(nil, fields{`lens`: nil, `torch`: nil, `hdr_on`: nil, `focus_diopters`: nil, `camera_height`: nil}),
		`refused`: settingFields(nil, fields{`camera`: nil, `frames`: nil}),
		`heat`:    nil, `low_power`: nil, `battery`: nil, `same_device`: nil,
		// colors_changed does not say by what, as an aid for the eyes tells of
		// the person
		`screen_brightness`: nil, `auto_brightness`: nil, `night_filter`: nil, `colors_changed`: nil,
	}
	resultFields = fields{
		`run`: nil, `step`: nil, `camera_frames`: nil,
		`records`: {`sent`: nil, `lost`: nil},
		`frames`:  {`asked`: nil, `taken`: nil},
		`app`:     {`cpu_ms`: nil, `memory_left_mb`: nil, `web_page`: nil},
	}
	framesFields = fields{`run`: nil, `frames`: {`taken`: nil, `sent`: nil, `lost`: nil}}
)

// keep returns a value without all that is not in f, and the names of that. name
// is the value's own.
func (f fields) keep(value any, name string) (kept any, left []string) {
	switch value := value.(type) {
	case map[string]any:
		if f == nil {
			break
		}
		if name != `` {
			name += `.`
		}
		for _, member := range slices.Sorted(maps.Keys(value)) {
			inner, ok := f[member]
			if !ok {
				delete(value, member)
				left = append(left, name+member)
				continue
			}
			var more []string
			value[member], more = inner.keep(value[member], name+member)
			left = append(left, more...)
		}
		return value, left
	case []any:
		for i := range value {
			var more []string
			value[i], more = f.keep(value[i], name)
			left = append(left, more...)
		}
		return value, left
	default:
		if f == nil || value == nil {
			return value, nil
		}
	}
	return nil, []string{name}
}

// maxLeftOut bounds what a device can put into the log with made-up names.
const maxLeftOut = 100

// keep is that of f. It logs each name that it leaves out once, so that whoever
// adds a value to a report notices that the list lacks it.
func (d *Diag) keep(f fields, what string, object json.RawMessage) json.RawMessage {
	var value any
	in := json.NewDecoder(bytes.NewReader(object))
	in.UseNumber() // to write each number as it came
	if in.Decode(&value) != nil {
		return json.RawMessage(`null`)
	}
	value, left := f.keep(value, ``)
	kept, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage(`null`)
	}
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
