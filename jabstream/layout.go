package jabstream

import (
	"fmt"
	"image"

	"github.com/srlehn/serve/internal/barcodestream"
	"github.com/srlehn/serve/jabstream/receive"
)

const (
	minVersion = 1
	maxVersion = 32
)

// side returns the modules along a symbol side of the given version.
func side(version int) int { return 4*version + 17 }

// Nine of the largest symbols, with a byte in every module, have fewer
// parts than a docked frame can count; this does not compile otherwise.
const _ = uint(receive.MaxDockedOffset - 9*(4*maxVersion+17)*(4*maxVersion+17)/barcodestream.PartLen)

// fillArea lays out the symbols of one code that fills a rectangle of
// modules: the primary in the middle with about half of each side, and
// docked secondaries above, below, beside and at the corners. All
// symbols of a column share their width and all of a row their height,
// so the code has no gaps. Sides grow in steps of 4 modules, so fewer
// than 4 stay free each way, unless the rectangle is larger than three
// of the largest symbols. A direction too short for three symbols has
// only the primary's, and with single set both do.
//
// The first position and version are the primary's. The positions are
// those of ISO/IEC 23634, which also fixes the hosts: the corners dock
// to the symbols above and below the primary, so the docking tree
// mirrors about both axes.
func fillArea(area image.Point, single bool) (positions []int, versions []image.Point, err error) {
	if min(area.X, area.Y) < side(minVersion) {
		return nil, nil, fmt.Errorf(`jabstream: an area of %dx%d modules is too small for a symbol`, area.X, area.Y)
	}
	var outerX, outerY int
	innerX, innerY := largest(area.X), largest(area.Y)
	if !single {
		outerX, innerX = divide(area.X)
		outerY, innerY = divide(area.Y)
	}
	for _, symbol := range []struct {
		position int
		version  image.Point
	}{
		{0, image.Pt(innerX, innerY)},
		{1, image.Pt(innerX, outerY)},
		{2, image.Pt(innerX, outerY)},
		{3, image.Pt(outerX, innerY)},
		{4, image.Pt(outerX, innerY)},
		{6, image.Pt(outerX, outerY)},
		{7, image.Pt(outerX, outerY)},
		{9, image.Pt(outerX, outerY)},
		{10, image.Pt(outerX, outerY)},
	} {
		if symbol.version.X == 0 || symbol.version.Y == 0 {
			continue
		}
		positions = append(positions, symbol.position)
		versions = append(versions, symbol.version)
	}
	return positions, versions, nil
}

// docked reports whether a code of the plan has more than one symbol. An area
// that is too short for three each way holds only one.
func (p Plan) docked() bool {
	return !p.Single && max(p.Area.X, p.Area.Y) >= dockedLength
}

// dockedLength is the least length in modules that divide splits.
const dockedLength = 3 * (4*minVersion + 17)

// largest returns the largest side version that fits a length in modules.
func largest(length int) int { return min((length-side(0))/4, maxVersion) }

// divide splits a length in modules into an outer, an inner and an
// equal outer side version, the inner side nearest to half the length.
// The outer version is 0 if the length holds only one symbol.
func divide(length int) (outer, inner int) {
	if length < dockedLength {
		return 0, largest(length)
	}
	// three sides add up to 4 modules per version step and 3*side(0)
	steps := min((length-3*side(0))/4, 3*maxVersion)
	best := length
	for o := minVersion; o <= maxVersion; o++ {
		i := steps - 2*o
		if i < minVersion || i > maxVersion {
			continue
		}
		if off := max(2*side(i)-length, length-2*side(i)); outer == 0 || off < best {
			outer, inner, best = o, i, off
		}
	}
	return outer, inner
}
