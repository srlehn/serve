# qrstream wire format, version 3

Normative description; enough to write an independent implementation.

## Symbol

Each frame is one QR symbol (ISO/IEC 18004), any version 1-40, any EC
level. All frames of a stream use the same version and EC level (keeps
finder-pattern geometry static for a scanning camera). The frame bytes
are carried in 8-bit byte mode; the symbol is filled to its exact
byte-mode data capacity except for the final frame, which may be
shorter. Standard 4-module quiet zone.

## Frame

```text
offset length field
0      2      magic: 0x71 0x53 ("qS")
2      1      high nibble: format version = 3
              low nibble: flags
3      4      fileID, big endian: CRC-32C (Castagnoli) of the
              complete payload (the possibly-compressed container)
7      2      seq, big endian: 0-based frame index
9      2      total, big endian: frame count; 0 is invalid
11     ...    payload chunk: payload[seq*per : (seq+1)*per] where
              per = capacity(version, level) - 11
```

Flags:

- Bit 0 enables fountain mode, where seq/total are reinterpreted as
  block seed and source-block count. See "Fountain mode".
- Bit 1 stores the container without compression.
- Bits 2-3 are reserved and must be zero.

A decoder must reject frames whose magic or format version differ,
and treat fileID as the stream key: frames with different fileIDs
belong to different streams; frames with the same fileID but
conflicting total or flags are corrupt.

## Container

The payload, after concatenating chunks in seq order and verifying
CRC-32C(payload) == fileID, is:

```text
zstd(container)          if flags bit 1 clear
container                if flags bit 1 set
```

with

```text
container = uvarint(len(name)) ‖ name ‖ file bytes
```

`uvarint` is Go's `encoding/binary` unsigned varint. `name` is the
file name as UTF-8, no path. `zstd()` is a single zstd frame (RFC
8878) at the encoder's highest compression level, without the
optional frame checksum - whole-file integrity is the fileID. Its
window is at most 8 MiB; a receiver may reject a frame that declares
a larger one, which bounds its decompression memory independently of
the sender. The
encoder sets the store flag when compression does not shrink the
container ("store if bigger").

End of stream: there is no terminator frame; `total` in every frame is
the end signal. Collection is complete when all seq 0..total-1 are
held (sequential mode) or all source blocks are recovered (fountain
mode). Whole-file integrity is the fileID check; per-frame integrity
is the QR symbol's own Reed-Solomon coding (a frame either decodes
correctly or not at all).

Determinism: no timestamps or randomness anywhere; identical
name+data+options produce identical frames and fileID.

## Fountain mode (flags bit 0)

Rateless random linear coding over GF(2): every frame is the XOR of a
seed-determined subset of K fixed source blocks, so a receiver
reconstructs from *any* frame subset that spans the K blocks, which
takes barely more than K frames - no specific frame is ever "the
missing one".

Frame reinterpretation: `seq` carries the **block seed**, `total`
carries **K**, the source-block count. The `seq < total` rule of
sequential mode does not apply; seeds are arbitrary uint16 values and
duplicates are free. Every chunk has exactly `per` bytes (frames
always fill the symbol).

Message construction: because the padding to whole blocks is not
recoverable from K alone, the payload carries its own length:

```text
message = uvarint(len(payload)) ‖ payload ‖ zero padding to K*per
```

K is the smallest count such that `K*per >= len(uvarint ‖ payload)`.
The K source blocks are `message[i*per : (i+1)*per]`. `fileID` remains
CRC-32C of the (unpadded) payload.

Groups: the K source blocks are split into `G = ceil(K / 4096)`
groups, and each frame mixes blocks of one group only, so that a
receiver solves at most 4096 blocks together. The frame with seed s
belongs to group `g = s mod G`, which holds the blocks
`[floor(K*g/G), floor(K*(g+1)/G))`; let n be their count and lo the
first.

Block composition for a seed, in unsigned 64-bit integer arithmetic
that wraps:

1. Let `bitlen(n)` be the number of bits of n, and
   `w = max(1, min(2*bitlen(n), floor(n/2)))`. Each block is
   included with probability w/n, which is close to 3 ln n / n.
1. Start a SplitMix64 generator with state = seed. Each output adds
   0x9e3779b97f4a7c15 to the state, then takes z = state,
   z = (z ^ z>>30) * 0xbf58476d1ce4e5b9,
   z = (z ^ z>>27) * 0x94d049bb133111eb, and returns z ^ z>>31.
1. For i = 0, 1, ..., n-1 in order, draw one output r; block lo+i is
   selected if `r mod n < w`.
1. If no block was selected, repeat the previous step with the same
   generator, which goes on from where it stopped.
1. The chunk is the XOR of the selected source blocks.

`internal/barcodestream/fountain.go` is the reference implementation.
The receiver solves each group's frames by Gaussian elimination over
GF(2); the file is complete once every group is solved.

The encoder emits one loop of ceil(K * redundancy) frames with seeds
0,1,2,… (redundancy 2 by default, the factor txqr validated on real
cameras); this is an encoder choice, not part of the format - a
decoder accepts any seeds in any order. A live stream need not repeat a
short loop: serve's goes on through all 65536 seeds, so that a frame
which a camera cannot read does not come back in every pass.
Determinism is preserved: the seed fully determines each frame.

## Defaults and rationale

Default symbol: version 25, EC level Q (715 data bytes, 25%
correction). Camera robustness degrades sharply above ~v30 because
pixels per module shrink. Header overhead is 11 bytes/frame ≈ 1.5% at
v25-Q.
