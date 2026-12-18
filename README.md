# serve

Share the current directory over HTTP/HTTPS: browse, upload, download, fetch a
folder as a `.tar.zst`, or move files between devices with QR codes. On startup
it prints the reachable URLs, each with a scannable QR code.

## Usage

```
cd the/directory
go run github.com/srlehn/serve@latest
```

Listens on `:8000` (HTTP) and `:8443` (HTTPS, self-signed).

Flags:

- `-upload-limit` maximum upload size, e.g. `500MB`, `2GiB` (`0` = unlimited)
- `-browser-log` log browser scanner diagnostics
- `-store-frames` store scanned camera frames as lossless PNGs plus a `frames.jsonl` metadata log; the value is a filename prefix (trailing `/` for a directory)

Browser diagnostics and frame storage require enabling Developer mode in the
page settings as well as the corresponding server flag. The setting is stored
per browser origin.

## Standalone HTML

`make static-html` builds `serve.html`. Open it directly in a modern browser
(`file://`); no server, extraction or network connection is needed. It
supports sending local files and receiving QR/JAB Code streams (ISO 4/8
colors). Camera reception requires a browser that grants camera access to
local HTML files. HTTP file browsing, uploads, directory archives and frame
storage are not part of this offline mode.

The Go WASM modules are gzip-compressed and Base64-embedded; the browser
uses its native `DecompressionStream`. If Binaryen's `wasm-opt` is on PATH,
the packer first optimizes temporary copies with `-Oz`. No optimizer is
downloaded automatically. Use `make static-html WASM_OPT=none` to disable it,
or `WASM_OPT=/path/to/wasm-opt` to select an installed optimizer.

## JAB Code streams

`/jab/<file>` shows a file or folder as a loop of JAB Code symbols, an
experimental color alternative to the QR codes. The page opens it with the
defaults; opened by its URL it takes these query parameters, for example
`/jab/photo.jpg?colors=8&ecc=6`:

- `colors` module colors, `4` or `8` (default `8`); builds with the tag
  `jabcode_non_iso_encode` add `16` to `256`
- `ecc` error correction level, `1` to `10` (default `3`); a higher level
  repairs more and carries less per symbol
- `version` symbol size, `1` to `32` (default `20`); a lower version has fewer
  modules, which are larger at the same size on screen
- `module` pixels per module, `1` to `16` (default `8`)
- `fps` symbols per second, `0.1` to `60` (default `5`); symbols are rendered
  on several CPU cores, and a rate beyond what the cores keep up with sends
  each symbol as soon as it is ready

The start and the end of each stream are logged with its settings and the time
in Unix milliseconds.

## License

[MIT](LICENSE), Copyright (c) 2022, 2026 Simon Robin Lehn
