package barcodestream

// Raptor-style fountain code of one source block (FORMAT.md, "Fountain
// code"). A precode extends the K source parts by S LDPC and H
// half-weight parity parts to L intermediate parts. Every coded part is
// the XOR of a few intermediate parts drawn by its seed. The precode
// recovers what the sparse coded parts leave uncovered, so a receiver
// needs barely more than K coded parts, and inactivation decoding takes
// time close to linear in K, where a dense code's elimination is cubic.
// The code is not systematic on purpose: with most source parts already
// held, a sparse repair part often covers only known parts and adds
// nothing, which costs far more parts than it saves.

import (
	"encoding/binary"
	"math/bits"
	"slices"
)

// maxBlockParts bounds the parts of a source block. Beyond it this
// precode loses its strength, and a receiver needs many more parts
// beyond k to decode a block.
const maxBlockParts = 1 << 15

// degreeThresholds and degrees are the coded-part degree distribution:
// a 20-bit draw v gives degrees[j] for the first j with v <
// degreeThresholds[j].
var (
	degreeThresholds = [...]uint32{10241, 491582, 712794, 831695, 948446, 1032189, 1 << 20}
	degrees          = [...]int{1, 2, 3, 4, 10, 11, 40}
)

// code holds the precode geometry of a source block of k parts.
type code struct {
	k, s, h int
	l       int // intermediate parts, k+s+h
	lp      int // smallest prime >= l
}

func newCode(k int) *code {
	x := 1
	for x*(x-1) < 2*k {
		x++
	}
	s := nextPrime((k+99)/100 + x)
	h := 1
	for binomial(h, (h+1)/2) < uint64(k+s) {
		h++
	}
	c := &code{k: k, s: s, h: h, l: k + s + h}
	c.lp = nextPrime(c.l)
	return c
}

// halfWeight calls visit for each of the first k+s intermediate parts
// with its half-weight pattern: bit h set adds the part to the
// half-weight parity part h. The patterns are the Gray codes with
// ceil(h/2) bits set, in order.
func (c *code) halfWeight(visit func(j int, pattern uint32)) {
	weight := (c.h + 1) / 2
	j := 0
	for m := uint32(0); j < c.k+c.s; m++ {
		if g := m ^ m>>1; bits.OnesCount32(g) == weight {
			visit(j, g)
			j++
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

func nextPrime(n int) int {
	for n = max(n, 2); ; n++ {
		prime := true
		for d := 2; d*d <= n; d++ {
			if n%d == 0 {
				prime = false
				break
			}
		}
		if prime {
			return n
		}
	}
}

func binomial(n, r int) uint64 {
	out := uint64(1)
	for i := range r {
		out = out * uint64(n-i) / uint64(i+1)
	}
	return out
}

// ldpc returns the three LDPC parity parts, as offsets from k, that the
// source part i is added to.
func (c *code) ldpc(i int) [3]int {
	a := 1 + (i/c.s)%(c.s-1)
	b := i % c.s
	return [3]int{b, (b + a) % c.s, (b + 2*a) % c.s}
}

// row appends the intermediate parts the coded part with in-block index
// e of block z is the XOR of; they are distinct.
func (c *code) row(z uint64, e uint32, dst []int32) []int32 {
	state := partSeed(z, uint64(e))
	v := uint32(splitMix64(&state) >> 44)
	d := degrees[len(degrees)-1]
	for j, limit := range degreeThresholds {
		if v < limit {
			d = degrees[j]
			break
		}
	}
	lp := uint64(c.lp)
	a := 1 + splitMix64(&state)%(lp-1)
	b := splitMix64(&state) % lp
	for b >= uint64(c.l) {
		b = (b + a) % lp
	}
	dst = append(dst, int32(b))
	for range min(d, c.l) - 1 {
		b = (b + a) % lp
		for b >= uint64(c.l) {
			b = (b + a) % lp
		}
		dst = append(dst, int32(b))
	}
	return dst
}

// intermediate extends the k source parts of t bytes in src to the l
// intermediate parts.
func (c *code) intermediate(src []byte, t int) []byte {
	out := make([]byte, c.l*t)
	copy(out, src)
	part := func(i int) []byte { return out[i*t : (i+1)*t] }
	for i := range c.k {
		for _, b := range c.ldpc(i) {
			xorPart(part(c.k+b), part(i))
		}
	}
	c.halfWeight(func(j int, g uint32) {
		for ; g != 0; g &= g - 1 {
			xorPart(part(c.k+c.s+bits.TrailingZeros32(g)), part(j))
		}
	})
	return out
}

// partSeed returns the seed of the coded part with in-block index e of
// source block z.
func partSeed(z, e uint64) uint64 {
	return z<<32 | e
}

// part writes the coded part with in-block index e of block z, built
// from the intermediate parts inter, into dst.
func (c *code) part(inter []byte, t int, z uint64, e uint32, dst []byte) {
	clear(dst)
	var buf [40]int32
	for _, i := range c.row(z, e, buf[:0]) {
		xorPart(dst, inter[int(i)*t:(int(i)+1)*t])
	}
}

// decode recovers the k source parts of t bytes of block z from coded
// parts and their in-block indices, or reports false when they do not
// determine the block yet. Duplicate parts are harmless. It solves the
// precode and the coded parts together by inactivation decoding: peel
// the sparse rows while one has a single unknown, set unknowns aside as
// inactive when none has, solve the inactive unknowns densely, then
// substitute back.
func (c *code) decode(t int, z uint64, index []uint32, data [][]byte) ([]byte, bool) {
	// sparse rows: the s LDPC rows, then one per coded part; their
	// columns are flattened into cols
	nRows := c.s + len(index)
	start := make([]int32, nRows+1)
	var cols []int32
	ldpcCount := make([]int32, c.s)
	for i := range c.k {
		for _, b := range c.ldpc(i) {
			ldpcCount[b]++
		}
	}
	for b := range c.s {
		start[b+1] = start[b] + ldpcCount[b] + 1
	}
	cols = make([]int32, start[c.s], start[c.s]+int32(5*len(index)))
	fill := slices.Clone(start[:c.s])
	for i := range c.k {
		for _, b := range c.ldpc(i) {
			cols[fill[b]] = int32(i)
			fill[b]++
		}
	}
	for b := range c.s {
		cols[fill[b]] = int32(c.k + b)
	}
	for r, e := range index {
		cols = c.row(z, e, cols)
		start[c.s+r+1] = int32(len(cols))
	}
	row := func(r int) []int32 { return cols[start[r]:start[r+1]] }

	// column to rows
	colStart := make([]int32, c.l+1)
	for _, col := range cols {
		colStart[col+1]++
	}
	for i := range c.l {
		colStart[i+1] += colStart[i]
	}
	colRows := make([]int32, len(cols))
	colFill := slices.Clone(colStart[:c.l])
	for r := range nRows {
		for _, col := range row(r) {
			colRows[colFill[col]] = int32(r)
			colFill[col]++
		}
	}

	const (
		unknown = iota
		resolved
		inactive
	)
	state := make([]uint8, c.l)
	pivot := make([]int32, c.l) // the row a resolved column is solved by
	inactiveAt := make([]int32, c.l)
	var order, inactives []int32 // resolved columns in order, inactive ones
	used := make([]bool, nRows)
	deg := make([]int32, nRows)
	xr := make([]int32, nRows) // XOR of a row's unknown columns
	var queue []int32
	buckets := make([][]int32, 64)
	push := func(r int32) {
		switch d := deg[r]; {
		case d == 1:
			queue = append(queue, r)
		case d > 1:
			bucket := min(int(d), len(buckets)-1)
			buckets[bucket] = append(buckets[bucket], r)
		}
	}
	for r := range nRows {
		deg[r] = int32(len(row(r)))
		for _, col := range row(r) {
			xr[r] ^= col
		}
		push(int32(r))
	}
	drop := func(col int32) {
		for _, r := range colRows[colStart[col]:colStart[col+1]] {
			if used[r] {
				continue
			}
			deg[r]--
			xr[r] ^= col
			push(r)
		}
	}
	unknowns := c.l
	for unknowns > 0 {
		for len(queue) > 0 && unknowns > 0 {
			r := queue[len(queue)-1]
			queue = queue[:len(queue)-1]
			if used[r] || deg[r] != 1 {
				continue
			}
			col := xr[r]
			used[r] = true
			state[col], pivot[col] = resolved, r
			order = append(order, col)
			unknowns--
			drop(col)
		}
		if unknowns == 0 {
			break
		}
		// no row has a single unknown: take a row with the fewest and
		// set all its unknowns but the rarest aside
		r := int32(-1)
		for b := 2; b < len(buckets)-1 && r < 0; b++ {
			for len(buckets[b]) > 0 {
				cand := buckets[b][len(buckets[b])-1]
				buckets[b] = buckets[b][:len(buckets[b])-1]
				if !used[cand] && deg[cand] == int32(b) {
					r = cand
					break
				}
			}
		}
		if r < 0 {
			// the last bucket holds every longer row: take the shortest
			last := buckets[len(buckets)-1]
			kept := last[:0]
			for _, cand := range last {
				if used[cand] || deg[cand] < int32(len(buckets)-1) {
					continue
				}
				kept = append(kept, cand)
				if r < 0 || deg[cand] < deg[r] {
					r = cand
				}
			}
			buckets[len(buckets)-1] = kept
		}
		if r < 0 {
			for col := range int32(c.l) {
				if state[col] == unknown {
					state[col], inactiveAt[col] = inactive, int32(len(inactives))
					inactives = append(inactives, col)
					unknowns--
					drop(col)
				}
			}
			break
		}
		keep := int32(-1)
		for _, col := range row(int(r)) {
			if state[col] == unknown && (keep < 0 || colStart[col+1]-colStart[col] < colStart[keep+1]-colStart[keep]) {
				keep = col
			}
		}
		for _, col := range row(int(r)) {
			if state[col] == unknown && col != keep {
				state[col], inactiveAt[col] = inactive, int32(len(inactives))
				inactives = append(inactives, col)
				unknowns--
				drop(col)
			}
		}
	}

	// Each resolved column is a combination of inactive columns plus a
	// known part, in its order: its pivot row's other columns are
	// inactive or resolved before it. Columns peeled before the first
	// inactivation depend on no inactive column; mixed marks the rest,
	// so that most combinations are skipped.
	words := (len(inactives) + 63) / 64
	comb := make([]uint64, c.l*words)
	mixed := make([]bool, c.l)
	known := make([]byte, c.l*t)
	combOf := func(col int32) []uint64 { return comb[int(col)*words : (int(col)+1)*words] }
	knownOf := func(col int32) []byte { return known[int(col)*t : (int(col)+1)*t] }
	rhs := func(r int32) []byte {
		if int(r) < c.s {
			return nil
		}
		return data[int(r)-c.s]
	}
	for _, col := range inactives {
		combOf(col)[inactiveAt[col]/64] |= 1 << (inactiveAt[col] % 64)
		mixed[col] = true
	}
	// mix adds column col to a dense row's coefficients and known part
	mix := func(coeff []uint64, k []byte, col int32) bool {
		if state[col] == resolved {
			xorPart(k, knownOf(col))
		}
		if !mixed[col] {
			return false
		}
		xorWords(coeff, combOf(col))
		return true
	}
	for _, col := range order {
		r := pivot[col]
		dst, k := combOf(col), knownOf(col)
		if b := rhs(r); b != nil {
			copy(k, b)
		}
		for _, other := range row(int(r)) {
			if other != col && mix(dst, k, other) {
				mixed[col] = true
			}
		}
	}

	// the dense system over the inactive columns: the rows left unused,
	// then the half-weight rows
	var dense [][]uint64
	var denseRHS [][]byte
	for r := range int32(nRows) {
		if used[r] {
			continue
		}
		coeff, v := make([]uint64, words), make([]byte, t)
		if b := rhs(r); b != nil {
			copy(v, b)
		}
		for _, col := range row(int(r)) {
			mix(coeff, v, col)
		}
		dense, denseRHS = append(dense, coeff), append(denseRHS, v)
	}
	first := len(dense)
	for h := range c.h {
		coeff, v := make([]uint64, words), make([]byte, t)
		mix(coeff, v, int32(c.k+c.s+h))
		dense, denseRHS = append(dense, coeff), append(denseRHS, v)
	}
	c.halfWeight(func(j int, g uint32) {
		for ; g != 0; g &= g - 1 {
			h := first + bits.TrailingZeros32(g)
			mix(dense[h], denseRHS[h], int32(j))
		}
	})

	// Gauss-Jordan elimination: row i ends with its only coefficient
	// in column i
	n := len(inactives)
	for i := range n {
		w, bit := i/64, uint64(1)<<(i%64)
		p := -1
		for r := i; r < len(dense); r++ {
			if dense[r][w]&bit != 0 {
				p = r
				break
			}
		}
		if p < 0 {
			return nil, false
		}
		dense[i], dense[p] = dense[p], dense[i]
		denseRHS[i], denseRHS[p] = denseRHS[p], denseRHS[i]
		for r := range dense {
			if r != i && dense[r][w]&bit != 0 {
				xorWords(dense[r][w:], dense[i][w:])
				xorPart(denseRHS[r], denseRHS[i])
			}
		}
	}

	// values: the inactive columns from the dense solution, then each
	// resolved column from its pivot row, in order
	value := make([]byte, c.l*t)
	valueOf := func(col int32) []byte { return value[int(col)*t : (int(col)+1)*t] }
	for i, col := range inactives {
		copy(valueOf(col), denseRHS[i])
	}
	for _, col := range order {
		r := pivot[col]
		v := valueOf(col)
		if b := rhs(r); b != nil {
			copy(v, b)
		}
		for _, other := range row(int(r)) {
			if other != col {
				xorPart(v, valueOf(other))
			}
		}
	}
	return value[:c.k*t], true
}

func xorWords(dst, src []uint64) {
	for i := range dst {
		dst[i] ^= src[i]
	}
}

// xorPart XORs src into dst, both a part of a multiple of 8 bytes: parts
// are a few words long, too short for XORBytes to pay off.
func xorPart(dst, src []byte) {
	for i := 0; i+8 <= len(dst); i += 8 {
		binary.LittleEndian.PutUint64(dst[i:], binary.LittleEndian.Uint64(dst[i:])^binary.LittleEndian.Uint64(src[i:]))
	}
}
