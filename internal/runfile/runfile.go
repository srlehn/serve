// Package runfile makes the files that hands-free test runs send. A page that
// encodes the codes of a run itself makes the same file as serve from the few
// bytes of its seed.
package runfile

import (
	"encoding/hex"
	"errors"
	"math/rand/v2"
)

const Name = `run.bin`

// maxSize bounds what a page is asked to make.
const maxSize = 64 << 20

// Seed stands for one file of each size. Its text form is hexadecimal.
type Seed [32]byte

func (s Seed) String() string { return hex.EncodeToString(s[:]) }

func ParseSeed(text string) (s Seed, err error) {
	if hex.DecodedLen(len(text)) != len(s) {
		return s, errors.New(`runfile: a seed has 64 hexadecimal digits`)
	}
	_, err = hex.Decode(s[:], []byte(text))
	return s, err
}

// Bytes returns the file of size bytes. They are random, so that nothing
// compresses them.
func (s Seed) Bytes(size int) ([]byte, error) {
	if size < 0 || size > maxSize {
		return nil, errors.New(`runfile: no file has this size`)
	}
	data := make([]byte, size)
	rand.NewChaCha8(s).Read(data)
	return data, nil
}
