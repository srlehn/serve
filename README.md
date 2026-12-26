# serve

Share the current directory over HTTP/HTTPS, or encode a file or folder as
a scannable JAB Code animation.

## Web UI

```sh
git clone https://github.com/srlehn/serve
make -C serve build
cd the/directory
/path/to/serve/serve webui
```

A build needs Go and `make`, as it first compiles the scanners of the page. So
`go run` and `go install` with the address of the module do not work.

Run `serve webui` from the directory you want to share. It listens on `:8000`
(HTTP) and `:8443` (HTTPS, self-signed) and prints the reachable URLs with
scannable QR codes. The page supports browsing, uploads, downloads, folder
archives, and QR and JAB Code transfers. Files and folders selected in the list
go together as one `.tar.zst` archive, by the buttons of the list's first row.

The shared files and folders have their addresses below `/f/`, such as
`http://192.168.0.2:8000/f/photos/a.jpg`, so that none of them can have the
address of a part of serve. `/` leads there.

From a checkout, `make build` builds the `serve` binary and `make run` starts
the server. Both enable high-color JAB encoding and decoding, as do
`make test` and `make static-html`.

Pass server flags after `webui`, for example
`serve webui --upload-limit 2GiB`.

- `--tls-cert` and `--tls-key` load a PEM certificate and matching private key
  for HTTPS; both are required together. Without them, Serve generates a
  temporary self-signed certificate in memory. Keep the private key outside
  the directory being served, and make sure the certificate covers the
  hostname or IP address clients use.
- `--upload-dir` existing directory that takes all uploads, instead of the one
  being served. Then nobody can replace a served file.
- `--upload-limit` maximum upload size, e.g. `500MB`, `2GiB` (`0` = unlimited)

## Export a JAB Code animation

```sh
serve encode photo.jpg
serve encode -o photos.apng --colors 16 --fps 10 photos/
serve encode -o photos.mkv --fps 10 photos/
```

By default, the output is `INPUT.jab.gif` beside the input. `-o` selects
the output format by extension. GIF and APNG loop automatically. Set your
video player to loop for continuous playback of an MKV. APNG and lossless
FFV1/MKV need `ffmpeg` on PATH. Use either for more than 50 symbols/s, which
no GIF shows.

Play at native size, or scale by an integer factor with smoothing off to keep
the module edges sharp. Point the JAB Code scanner at the playback. Serve
verifies that one pass can reconstruct the payload. Folders are sent as
`.tar.zst` archives. Use `serve encode -h` for palette, ECC, and geometry
options. More than 8 colors require the build produced by `make build` or
an equivalent build with the high-color tags.

## Standalone HTML

`make static-html` builds `serve.html`. Open it directly in a modern browser
(`file://`); no server, extraction or network connection is needed. It
supports sending local files and receiving QR/JAB Code streams with 4 to 256
JAB colors. Camera reception requires a browser that grants camera access to
local HTML files. HTTP file browsing, uploads, directory archives and frame
storage are not part of this offline mode.

A file or folder chosen in a standalone page or dropped anywhere on it is sent, a
folder or several files as one `.tar.zst` archive. A chosen folder comes without
the empty folders in it, as browsers do not tell of them. Chromium hands no
dropped folders to a page that was opened from disk; choose them there.

The Go WASM modules are gzip-compressed and Base64-embedded; the browser
uses its native `DecompressionStream`. If Binaryen's `wasm-opt` is on PATH,
the packer first optimizes temporary copies with `-Oz`. No optimizer is
downloaded automatically. Use `make static-html WASM_OPT=none` to skip it, which
is faster and makes the page slightly larger, or `WASM_OPT=/path/to/wasm-opt` to
select an installed optimizer.

## QR streams

The QR sender sidebar offers error correction (default Q) and symbols per
second (default 2). The settings are available in Developer mode and on
direct sender links. A link such as `/qr/photo.jpg?ecc=H&fps=3` presets
the controls. Valid ECC levels are L, M, Q and H. The rate range is
0.1 to 60 symbols per second. QR always includes its quiet zone. `name` is as
for JAB Code below.

## JAB Code streams

`/jab/<file>` shows a file or folder as a loop of JAB Code symbols, an
experimental color alternative to the QR codes. The page opens it with the
defaults and an `area` that fills the sender. The wheel or a pinch on the code
makes its modules larger or smaller, and a middle click sets them back to the
default. Opening a `/jab/` link in a browser shows the sender with its
settings sidebar. Other clients get the modules and colors of each code, which
the page draws itself, in the form that `internal/modulestream` describes. A
link with both `area` and `module` keeps that geometry when the window
resizes. Use fullscreen if the code needs more room. For example,
`/jab/photo.jpg?colors=8&ecc=6` sets the colors and ECC.

- `colors` module colors, `4` or `8` (default `8`); builds with the tag
  `jabcode_non_iso_encode` add `16` to `256`
- `ecc` error correction level, `1` to `10` (serve's default is `1` with 8 and 16
  colors, `4` from 128, and `3` otherwise); a higher level repairs more and
  carries less per symbol
- `version` symbol size, `1` to `32` (default `20`); a lower version has fewer
  modules, which are larger at the same size on screen
- `area` a width and height in modules, such as `239x135`, for one code that
  fills them with a primary symbol and up to eight docked ones, in place of
  `version`; a receiver that misses some of the symbols keeps the others
- `single` `1` fills the `area` with one symbol of at most 145 modules a side;
  it spends less on color palettes than docked symbols, but is read whole or
  not at all (default `0`)
- `quiet` `1` adds a white quiet zone around the code, which JAB Code does not
  require (default `0`)
- `module` pixels per module on the screen, from `1` to `20` or more where the
  default is larger; the default depends on the colors and the screen
- `fps` codes per second, `0.1` to `60` (default with 8 colors `30` for an `area`
  of docked symbols and `20` for a single one, with other colors `15`, and `10`
  from 64); codes are encoded on the GPU if there is one that Vulkan can use, and
  otherwise on up to a quarter of the CPU cores, and a rate beyond what those keep
  up with sends each code as soon as it is ready
- `name` `0` sends the file's name and size only with the file itself. By
  default a stream also gives them from the start, in 0.2 % of its data, and a
  receiver shows them while it collects the file (default `1`)
- `send` any text: requests for the same file with the same text share what was
  compressed for the first of them, which is how the page changes a setting
  without a wait; only the last one is kept

A file that one symbol completes is shown as one still code instead of a
stream, in the smallest symbol that holds it, so that its modules are as large
as they can be. `/qr/` does the same.

The JAB Code scanner in the page also reads ordinary JAB Codes, which are not
part of a transfer, and shows their text.

A new stream of a file goes on with the parts after the last one an earlier
stream of it sent, whatever its `colors`, `ecc` and `version`: every symbol
plan carries the same parts, so a receiver that saw the earlier stream keeps
what it holds and gets new parts. The start and the end of each stream are
logged with its number, the index of its first part, its settings, the time
in Unix milliseconds, and as `bytes` the compressed size, which is what a
receiver has to get.

Files are compressed with zstd, and folders go out as a `.tar.zst` archive,
which is not compressed a second time.

## Development

[DEVELOPMENT.md](DEVELOPMENT.md) describes the debug features, test runs with a
phone, and how an app can use the page and the runs.

## License

[MIT](LICENSE), Copyright (c) 2022, 2026 Simon Robin Lehn
