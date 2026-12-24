package webui

import (
	"errors"
	"fmt"
	"image"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/srlehn/serve/jabstream"
	"github.com/srlehn/serve/qrstream"
)

const (
	// Limits of the settings a /jab/ request may choose. Version and
	// ECC span what JAB Code defines, and an area holds no more than
	// nine of the largest symbols, so the rate bounds the work one LAN
	// client can ask for.
	maxJABVersion = 32
	maxJABECC     = 10
	MinJABFPS     = 0.1
	MaxJABFPS     = 60
	// The page draws the codes, so the module size of a request is only
	// noted, up to more than any screen has room for.
	MaxShownModulePx = 1000

	// EveryCode is the redundancy that makes a stream send coded parts
	// without end: the format's 2^32 part indices before it repeats
	// one. A short loop brings back the symbols that a camera failed to
	// read, and a receiver may need one of them to finish; new coded
	// parts serve it as well, in another symbol.
	EveryCode = math.MaxFloat64
)

// QROptions reads the stream settings of a /qr/ request. The error text is
// meant for the client.
func QROptions(query url.Values) (qrstream.Options, error) {
	options := qrstream.Options{ModulePx: 1, Fountain: true, Redundancy: EveryCode, Still: true}
	if value := query.Get("ecc"); value != "" {
		var err error
		options.Level, err = qrstream.ParseLevel(value)
		if err != nil {
			return options, err
		}
	}
	if value := query.Get("fps"); value != "" {
		fps, err := strconv.ParseFloat(value, 64)
		if err != nil || !(fps >= 0.1 && fps <= 60) {
			return options, errors.New("fps must be a number from 0.1 to 60")
		}
		options.FPS = fps
	}
	var err error
	options.NoEarlyName, err = noEarlyName(query)
	return options, err
}

// noEarlyName reads whether a stream keeps the file's name for its end.
func noEarlyName(query url.Values) (bool, error) {
	switch query.Get(`name`) {
	case ``, `1`:
		return false, nil
	case `0`:
		return true, nil
	}
	return false, errors.New(`name must be 1 to send the file's name early or 0 to send it with the file only`)
}

// JABOptions reads the stream settings of a /jab/ request. A setting
// the query leaves out keeps jabstream's default. The error text is
// meant for the client.
func JABOptions(query url.Values, maxModulePx int) (*jabstream.Options, error) {
	options := jabstream.Options{Fountain: true, Redundancy: EveryCode, Still: true}
	if value := query.Get(`colors`); value != `` {
		colors, err := strconv.Atoi(value)
		if err != nil || !slices.Contains(jabstream.SupportedColors(), colors) {
			return nil, fmt.Errorf(`unsupported color count; this build supports %v`, jabstream.SupportedColors())
		}
		options.Plan.Colors = colors
	}
	for _, setting := range []struct {
		name   string
		target *int
		max    int
	}{
		{`ecc`, &options.Plan.ECC, maxJABECC},
		{`version`, &options.Plan.Version, maxJABVersion},
		{`module`, &options.ModulePx, maxModulePx},
	} {
		value := query.Get(setting.name)
		if value == `` {
			continue
		}
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > setting.max {
			return nil, fmt.Errorf(`%s must be a whole number from 1 to %d`, setting.name, setting.max)
		}
		*setting.target = n
	}
	switch query.Get(`single`) {
	case ``, `0`:
	case `1`:
		if query.Get(`area`) == `` {
			return nil, errors.New(`single needs an area`)
		}
		options.Plan.Single = true
	default:
		return nil, errors.New(`single must be 1 for an area of one symbol or 0 for docked ones`)
	}
	if value := query.Get(`area`); value != `` {
		area, err := parseArea(value)
		if err != nil {
			return nil, err
		}
		if options.Plan.Version != 0 {
			return nil, errors.New(`area and version exclude each other`)
		}
		options.Plan.Area = area
	}
	switch query.Get(`quiet`) {
	case ``, `1`:
	case `0`:
		options.Plan.NoQuietZone = true
	default:
		return nil, errors.New(`quiet must be 1 for a quiet zone around the code or 0 for none`)
	}
	if value := query.Get(`fps`); value != `` {
		fps, err := strconv.ParseFloat(value, 64)
		// the accepted range is tested, not the rejected one, so that
		// NaN, which ParseFloat reads, fails
		if inRange := fps >= MinJABFPS && fps <= MaxJABFPS; err != nil || !inRange {
			return nil, fmt.Errorf(`fps must be a number from %g to %d`, MinJABFPS, MaxJABFPS)
		}
		options.FPS = fps
	}
	var err error
	if options.NoEarlyName, err = noEarlyName(query); err != nil {
		return nil, err
	}
	return &options, nil
}

// parseArea reads a rectangle in modules such as 239x135.
func parseArea(value string) (image.Point, error) {
	errArea := errors.New(`area must be a width and height in modules such as 239x135`)
	width, height, ok := strings.Cut(value, `x`)
	if !ok {
		return image.Point{}, errArea
	}
	var area image.Point
	for _, side := range []struct {
		text   string
		target *int
	}{{width, &area.X}, {height, &area.Y}} {
		n, err := strconv.ParseUint(side.text, 10, 16)
		if err != nil || n == 0 {
			return image.Point{}, errArea
		}
		*side.target = int(n)
	}
	return area, nil
}
