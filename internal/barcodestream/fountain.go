package barcodestream

// Fountain core for the fountain mode (FORMAT.md, flags bit 0).

import (
	"crypto/subtle"
	"math/bits"
)

// maxGroupBlocks bounds the source blocks one code mixes. Solving
// takes memory quadratic and time cubic in the blocks solved together,
// which a browser receiver cannot afford for the largest files a sender
// admits; groups of this size keep both small, at the cost of a few
// percent more codes when there is more than one group, since misses
// then spread unevenly over the groups.
const maxGroupBlocks = 4096

// group returns the group index of the code with this seed among k
// source blocks, and the blocks [lo, hi) of that group. The groups take
// the seeds in turn and split the blocks evenly; FORMAT.md is
// normative.
func group(seed uint16, k int) (index, lo, hi int) {
	n := groups(k)
	index = int(seed) % n
	return index, k * index / n, k * (index + 1) / n
}

func groups(k int) int {
	return (k + maxGroupBlocks - 1) / maxGroupBlocks
}

// composition returns the blocks of a group of k, ascending, that the
// code block with this seed is the XOR of; FORMAT.md is normative. Each
// block is included with probability w/k, w close to 3 ln k. At that
// density a receiver needs about as few codes beyond k as with a dense
// random code, far fewer than with the soliton distributions of LT
// codes, while a code stays sparse to build. The derivation is
// integer-only, so every platform draws the same blocks.
func composition(seed uint16, k int) []int {
	w := uint64(max(1, min(2*bits.Len(uint(k)), k/2)))
	state := uint64(seed)
	for {
		var picks []int
		for i := range k {
			if splitMix64(&state)%uint64(k) < w {
				picks = append(picks, i)
			}
		}
		if len(picks) > 0 {
			return picks
		}
	}
}

// splitMix64 is Steele, Lea and Flood's SplitMix64 generator.
func splitMix64(state *uint64) uint64 {
	*state += 0x9e3779b97f4a7c15
	z := *state
	z = (z ^ z>>30) * 0xbf58476d1ce4e5b9
	z = (z ^ z>>27) * 0x94d049bb133111eb
	return z ^ z>>31
}

// xorBytes XORs src into dst; both must have the block length.
func xorBytes(dst, src []byte) {
	subtle.XORBytes(dst, dst, src)
}

// rowBytes is the memory of one solver row's coefficients.
func rowBytes(k int) int {
	return 8 * ((k + 63) / 64)
}

// solver solves code blocks for the source blocks by Gaussian
// elimination over GF(2), online as codes arrive. A set row i has its
// lowest coefficient at i; a new code is reduced by the rows of its
// lowest coefficients until it lands in an empty row or vanishes as
// redundant. Coefficients are bitsets: elimination fills the rows in,
// which makes index lists cost far more than bits.
type solver struct {
	k     int
	coeff [][]uint64 // nil for an empty row
	v     [][]byte
}

func newSolver(k int) *solver {
	return &solver{k: k, coeff: make([][]uint64, k), v: make([][]byte, k)}
}

// add takes the code block b, the XOR of the source blocks in
// components, and keeps b. It reports whether b added a row, i.e. was
// not redundant.
func (m *solver) add(components []int, b []byte) bool {
	row := make([]uint64, rowBytes(m.k)/8)
	for _, i := range components {
		row[i/64] |= 1 << (i % 64)
	}
	for w := 0; w < len(row); {
		if row[w] == 0 {
			w++
			continue
		}
		lead := w*64 + bits.TrailingZeros64(row[w])
		pivot := m.coeff[lead]
		if pivot == nil {
			m.coeff[lead], m.v[lead] = row, b
			return true
		}
		// the pivot's lowest coefficient is lead, so its words below w
		// are zero
		for i := w; i < len(row); i++ {
			row[i] ^= pivot[i]
		}
		xorBytes(b, m.v[lead])
	}
	return false
}

// reduce solves every row by back-substitution, highest first, so
// that a row's higher coefficients name rows already solved. Only
// valid once every row is set; idempotent.
func (m *solver) reduce() {
	for j := m.k - 1; j >= 0; j-- {
		row := m.coeff[j]
		row[j/64] &^= 1 << (j % 64)
		for w := j / 64; w < len(row); w++ {
			for row[w] != 0 {
				xorBytes(m.v[j], m.v[w*64+bits.TrailingZeros64(row[w])])
				row[w] &= row[w] - 1
			}
		}
		row[j/64] |= 1 << (j % 64)
	}
}
