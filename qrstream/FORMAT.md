# qrstream wire format, version 5

Normative description; enough to write an independent implementation.
The same frames travel in QR symbols (`/qr/`) and, sealed, in JAB Code
symbols (`/jab/`).

## Symbol

Each frame is one QR symbol (ISO/IEC 18004) whose byte-mode data
capacity holds the 14-byte header and at least one 8-byte part:
version 2 or above at level M, for instance. All frames of a stream
use the same version and EC level (keeps finder-pattern geometry
static for a scanning camera). The frame bytes are carried in 8-bit
byte mode. A frame carries as many whole parts as the symbol holds,
so less than one part of its capacity goes unused; the last frame of
a loop may carry fewer. Standard 4-module quiet zone.

A JAB Code symbol carries a sealed frame: the frame followed by its
CRC-32C, big endian. In a code of docked symbols the primary carries
one, and every docked symbol a docked frame:

```text
offset length field
0      2      big endian: 0x8000 + d, where the frame's first part has
              the index of the primary's first part + d, 0 < d < 2^15
2      8*n    n >= 1 parts of 8 bytes
2+8*n  4      CRC-32C, big endian, of the frame this stands for: the
              primary's header with that part index, then the parts
```

The primary names the stream for the whole code, so every code still
stands alone. The parts of a code follow one another from symbol to
symbol in docking order, and none is on the far side of a loop's end.

A picture of a changing display can hold docked symbols of two codes
that follow one another, or lack the primary. A receiver that has read
a code of the stream may then try the primary's headers of the codes
near it: the codes of a loop have the same number of parts, up to the
loop's end, and each goes on where the one before it ends. The checksum
tells which header is the right one.

The content of a code is that of its symbols in docking order, with
zero bytes from the end of each frame to the start of the next symbol.
A symbol too small for a frame holds only zero bytes. A frame does not
say how long it is: it ends at the first part after which its checksum
stands. A receiver that reads a code in part joins the symbols it has,
in the same order, and uses the frames that verify.

A JAB Code symbol read whole whose content does not start with the magic
below is no frame but an ordinary code, and a receiver shows its content
as UTF-8 text. A sender may put a short typed text into one, so that any
reader shows it, but not a text that starts with the magic. It uses 4 or
8 colors, and no error correction level at which some symbol sizes cannot
tell two of their bits apart: 1, 2 and 4.

## Frame

```text
offset length field
0      2      magic: 0x71 0x53 ("qS")
2      1      high nibble: format version = 5
              low nibble: flags
3      4      fileID, big endian: CRC-32C (Castagnoli) of the
              complete payload (the possibly-compressed container)
7      4      part, big endian: index of the frame's first part
11     3      K, big endian: the message's part count; 0 is invalid
14     8*n    n >= 1 parts of 8 bytes: parts part, part+1, ...,
              part+n-1
```

Flags:

- Bit 0 enables fountain mode, where parts are coded parts. See
  "Fountain mode".
- Bit 1 stores the container without compression.
- Bit 2 gives the file's name and size in some of the parts, and needs
  bit 0. See "Early name".
- Bit 3 marks the stream of a test run, whose file is worth nothing. A
  receiver of files must pass over it, without an error and without
  dropping the stream it is receiving.

A decoder must reject frames whose magic or format version differ,
which have bit 2 without bit 0, whose length after the header is not a
positive multiple of 8, or whose parts pass index 2^32 - 1, and in
sequential mode index K - 1. fileID is the stream key: frames with
different fileIDs belong to different streams; frames with the same
fileID but conflicting K or flags are corrupt, but for bit 2, which a
sender may change within a stream, and for bit 0: a file that was sent
in one mode may come in the other. The parts of the two do not go
together, so the receiver starts the file over.

Parts do not depend on the symbol: a frame of any version, level or
JAB plan carries the same part under the same index. A sender may so
change its symbol plan mid-stream and go on with the parts after the
last it sent, and the receiver keeps what it holds.

## Container

```text
container = uvarint(len(name)) ‖ name ‖ file bytes
payload   = zstd(container)    if flags bit 1 clear
            container          if flags bit 1 set
message   = uvarint(len(payload)) ‖ payload ‖ zero padding
```

`uvarint` is Go's `encoding/binary` unsigned varint. `name` is the
file name as UTF-8, no path. `zstd()` is a single zstd frame (RFC
8878) without the optional frame checksum: whole-file integrity is
the fileID. Its window is at most 8 MiB; a receiver may reject a frame
that declares a larger one, which bounds its decompression memory
independently of the sender. The encoder sets the store flag when
compression does not shrink the container ("store if bigger"), or when
the file starts with a zstd frame already.

The message is padded to K parts of 8 bytes, K the smallest count
that holds it, so it carries the payload's length. Message part i is
`message[8i : 8i+8]`. K is at most 2^24 - 1. A receiver verifies
CRC-32C(payload) == fileID once it holds the message.

End of stream: there is no terminator frame; K in every frame is the
end signal. Collection is complete when all K message parts are held
(sequential mode) or all source blocks are solved (fountain mode).
Per-frame integrity is the symbol's own Reed-Solomon coding: a frame
either decodes correctly or not at all.

Determinism: no timestamps or randomness anywhere; identical
name+data+options produce identical frames and fileID.

## Sequential mode (flags bit 0 clear)

Part i is message part i, for i < K.

## Fountain mode (flags bit 0 set)

Parts are coded parts of a Raptor-style code over GF(2), in the
manner of RFC 5053: any set of barely more than K coded parts rebuilds
the message, so no specific frame is ever "the missing one". Part
indices run from 0 to 2^32 - 1, and every index names a different
coded part.

All arithmetic is on unsigned 64-bit integers, wrapping. SplitMix64
with a state s: each output adds 0x9e3779b97f4a7c15 to s, then takes
z = s, z = (z ^ z>>30) * 0xbf58476d1ce4e5b9,
z = (z ^ z>>27) * 0x94d049bb133111eb, and returns z ^ z>>31.

### Source blocks

The K message parts are split into `Z = ceil(K / 32768)` source blocks;
block b holds the parts `[floor(K*b/Z), floor(K*(b+1)/Z))`.

Stream part n belongs to block `(n mod Z + h(r) mod Z) mod Z`, where
`r = floor(n / Z)` and h(r) is the first SplitMix64 output from state
r, and is that block's coded part with index e = r. Each run of Z
parts so holds one coded part of every block, and the hash rotates the
runs, so that a receiver reading symbols at a steady interval still
feeds every block.

### Code of one block

For a block of k source parts:

1. X is the smallest integer x >= 1 with x(x-1) >= 2k.
1. S is the smallest prime >= ceil(k/100) + X.
1. H is the smallest integer h >= 1 with binomial(h, ceil(h/2)) >=
   k + S.
1. L = k + S + H, and L' is the smallest prime >= L.

The L intermediate parts C[0..L-1] are:

1. C[i] = source part i, for i < k.
1. LDPC parts C[k..k+S-1], zero to start. For each i < k, with
   `a = 1 + floor(i/S) mod (S-1)` and `b = i mod S`, XOR C[i] into
   C[k+b], C[k+(b+a) mod S] and C[k+(b+2a) mod S].
1. Half-weight parts C[k+S..L-1]. Let g_0, g_1, ... be the values
   `m ^ floor(m/2)` for m = 0, 1, 2, ... that have exactly ceil(H/2)
   bits set, in order. C[k+S+h] is the XOR of the C[j], j < k+S,
   whose g_j has bit h set.

The coded part with index e of block z is the XOR of the intermediate
parts at the columns this draws, from SplitMix64 started at state
`z<<32 | e`:

1. v = (first output) >> 44. The degree d is 1, 2, 3, 4, 10, 11 or 40
   for the first of the bounds 10241, 491582, 712794, 831695, 948446,
   1032189, 2^20 that v is below.
1. a = 1 + (second output) mod (L'-1); b = (third output) mod L'.
1. While b >= L: b = (b+a) mod L'. Column b is the first.
1. min(d, L) - 1 times: b = (b+a) mod L', then while b >= L:
   b = (b+a) mod L'; column b is the next.

The columns are distinct. A receiver solves a block from its coded
parts and the LDPC and half-weight relations, L unknowns over GF(2),
with any method; inactivation decoding takes time close to linear in
k. `internal/barcodestream/raptor.go` is the reference implementation.

### Early name

The container gives the file's name only with the whole message. Under
flags bit 2 the stream also gives it in between, with the size of the
file, for a receiver to show meanwhile: a part whose index n has
`n mod 512 = 511` is not coded but holds one piece of this:

```text
info  = uvarint(len(name)) ‖ name ‖ uvarint(file size) ‖ zero padding
piece = i, one byte ‖ info[7i : 7i+7]
```

`name` has 1 to 255 bytes, and the size is that of the file bytes in the
container. There are M = ceil(len/7) pieces, and the part with index n
holds piece `(q mod M + h(floor(q / M)) mod M) mod M` with
`q = floor(n / 512)`, h as above: every piece comes once in M such
parts, and a receiver at a steady interval still gets all of them. A
receiver goes by the byte i alone and ignores pieces that give no valid
name.

Every other part is the same with and without the flag. The coded parts
that are left out cost a receiver nothing, as it needs no particular
one, but a finite loop has to be longer by them.

### Loops

The sender's loop is a choice of the encoder, not part of the format:
a decoder accepts any part indices in any order. serve's live streams
send all 2^32 part indices before one repeats. A finite loop, such as
an animated GIF, holds ceil(K * redundancy) parts from index 0
(redundancy 2 by default, the factor txqr validated on real cameras),
extended until its parts solve every block, so that a receiver that
holds the whole loop always rebuilds the file.

## Defaults and rationale

Default symbol: version 25, EC level Q (715 data bytes, 25%
correction), so a frame carries 87 parts in 710 bytes. Camera
robustness degrades sharply above ~v30 because pixels per module
shrink. Parts are 8 bytes so that what a symbol of any plan cannot
use stays below one part, and a part is small next to the header.
