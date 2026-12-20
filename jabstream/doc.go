// Package jabstream encodes a file into a sequence of JAB Code
// frames meant to be displayed as a repeating video loop, as a peer
// of package qrstream. Both share the same container, fountain
// coding, collector, and qS frame format; jabstream only swaps the
// symbol technology and adds a per-frame integrity envelope.
//
// Every raw qS frame is sealed as frame || CRC-32C(frame) with four
// big-endian checksum bytes, reducing the advertised per-frame
// capacity by four. In a code of docked symbols only the first names
// the stream, and the others' frames are shortened to their place in
// it, their parts and the checksum. QR symbols leave residual per-frame
// integrity to Reed-Solomon plus the stream fileID; JAB Code's
// soft-decision LDPC correction of a camera-damaged color symbol can
// instead produce a confidently wrong codeword, so a receiver must
// verify the envelope before reading any header field or collecting a
// frame.
//
// The encode side depends only on the dependency-light
// github.com/srlehn/jabcode/jabenc package. The receive side, the
// envelope check and the collector, is package
// github.com/srlehn/serve/jabstream/receive, which imports no jabcode
// at all: decoding camera images belongs to the jabcode module's
// reader, and the browser worker or a native app feeds the decoded
// symbol bytes to receive.Collector.
//
// qrstream/FORMAT.md is the normative wire-format specification, also of
// the envelope.
package jabstream
