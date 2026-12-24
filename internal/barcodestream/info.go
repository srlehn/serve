package barcodestream

import (
	"encoding/binary"
	"math"
	"math/bits"
	"unicode/utf8"
)

// The container keeps the file's name, but a receiver can read that only
// when it holds the whole message. So a sender may give the name and the
// size as well in place of some coded parts, which costs the transfer
// little: in fountain mode no particular part is needed.
const (
	// infoStride is the run of parts of which the last carries a piece of
	// the name. A receiver so needs about as many bytes for the name
	// whatever the capacity of a code.
	infoStride = 512
	// infoPieceLen is what a piece holds beside its index: a receiver may
	// start anywhere, so each says which one it is.
	infoPieceLen = PartLen - 1

	maxInfoName   = 255 // bytes, what file systems allow
	maxInfoLen    = 2 + maxInfoName + binary.MaxVarintLen64
	maxInfoPieces = (maxInfoLen + infoPieceLen - 1) / infoPieceLen
)

// isInfoPart reports whether the stream part n carries a piece of the name
// where the stream has them.
func isInfoPart(n uint64) bool { return n%infoStride == infoStride-1 }

// infoPieces returns the pieces that give name and size, or none for a
// name that no receiver takes.
func infoPieces(name string, size int) [][PartLen]byte {
	if name == "" || len(name) > maxInfoName || !utf8.ValidString(name) {
		return nil
	}
	content := binary.AppendUvarint(nil, uint64(len(name)))
	content = append(content, name...)
	content = binary.AppendUvarint(content, uint64(size))
	pieces := make([][PartLen]byte, (len(content)+infoPieceLen-1)/infoPieceLen)
	for i := range pieces {
		pieces[i][0] = byte(i)
		copy(pieces[i][1:], content[i*infoPieceLen:])
	}
	return pieces
}

// fileInfo collects the pieces of a stream's name and size.
type fileInfo struct {
	name string // empty until known, as size is 0
	size int64

	held   uint64 // bitset of the pieces held
	pieces [maxInfoPieces * infoPieceLen]byte
}

// add takes a piece. What does not give a name is ignored, since the
// transfer does not depend on it.
func (f *fileInfo) add(part []byte) {
	i := int(part[0])
	if i >= maxInfoPieces || f.held&(1<<i) != 0 {
		return
	}
	f.held |= 1 << i
	copy(f.pieces[i*infoPieceLen:], part[1:])
	content := f.pieces[:bits.TrailingZeros64(^f.held)*infoPieceLen]
	nameLen, n := binary.Uvarint(content)
	if f.name != "" || n <= 0 || nameLen == 0 || nameLen > maxInfoName || len(content) < n+int(nameLen) {
		return
	}
	name := content[n : n+int(nameLen)]
	size, n := binary.Uvarint(content[n+int(nameLen):])
	if n <= 0 || size > math.MaxInt64 || !utf8.Valid(name) {
		return
	}
	f.name, f.size = string(name), int64(size)
}

// frames returns a frame of the stream for each piece held.
func (f *fileInfo) frames(h header) [][]byte {
	var frames [][]byte
	h.flags |= flagInfo
	for held := f.held; held != 0; held &= held - 1 {
		i := bits.TrailingZeros64(held)
		h.part = uint32(i*infoStride + infoStride - 1)
		raw := make([]byte, headerLen, headerLen+PartLen)
		h.marshal(raw)
		raw = append(raw, byte(i))
		frames = append(frames, append(raw, f.pieces[i*infoPieceLen:(i+1)*infoPieceLen]...))
	}
	return frames
}
