// Package qrstream encodes a file into a sequence of QR-code frames
// meant to be displayed as a repeating video loop, and decodes such
// frames - in any order, with duplicates - back into the original
// file. Encoder and decoder are pure Go (no cgo, no external tools).
//
// # Pipeline
//
// The file is wrapped in a small container that preserves its name,
// compressed with zstd at maximum level (stored raw if
// incompressible), and split into parts of 8 bytes. Each frame carries
// a 14-byte binary header and as many parts as the 8-bit byte-mode
// capacity of the chosen QR version and error-correction level holds
// (ISO/IEC 18004):
//
//	off len field
//	0   2   magic "qS"
//	2   1   format version (high nibble) | flags (low nibble)
//	3   4   fileID: CRC-32C of the compressed container
//	7   4   part: index of the frame's first part
//	11  3   k: the message's part count (doubles as the end marker)
//
// The fileID groups frames of the same stream, rejects stale frames,
// and verifies the reassembled payload; per-frame integrity comes from
// the QR symbol's own Reed-Solomon coding. Output is deterministic:
// the same input yields the same frames and fileID. A flags bit
// selects the fountain mode (Options.Fountain), in which the parts are
// coded parts and any slightly more than k of them reconstruct the
// file. Parts are the same for every symbol version, so a receiver
// keeps them across a sender's change of version.
//
// # Encoding and serving
//
//	st, err := qrstream.Encode("file.bin", data, nil) // v25-Q default
//	for img, err := range st.Frames() {               // symbols in loop order,
//		...                                       // rendered on demand
//	}
//	http.Handle("/stream", st)   // live multipart motion stream
//
// # Decoding
//
//	c := qrstream.NewCollector()
//	for _, img := range stills { // photos, video frames, GIF frames
//		prog, err := c.Add(img)
//		if err == nil && prog.Done {
//			break
//		}
//	}
//	name, data, err := c.File()
//
// The Collector is frame-source-agnostic. Symbol extraction tries a
// ladder of binarization strategies (local hybrid, global histogram,
// Otsu re-threshold, 2x upscale, pure-barcode) and a multi-triple
// finder-pattern detector, which together decode hand-held photographs
// that defeat stock readers.
//
// FORMAT.md is the normative wire-format specification.
package qrstream
