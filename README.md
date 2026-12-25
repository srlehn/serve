# serve

Share the current directory over HTTP/HTTPS, or encode a file or folder as
a scannable JAB Code animation.

## Web UI

```
cd the/directory
go run github.com/srlehn/serve@latest webui
```

Run `serve webui` from the directory you want to share. It listens on `:8000`
(HTTP) and `:8443` (HTTPS, self-signed) and prints the reachable URLs with
scannable QR codes. The page supports browsing, uploads, downloads, folder
archives, and QR and JAB Code transfers.

The shared files and folders have their addresses below `/f/`, such as
`http://192.168.0.2:8000/f/photos/a.jpg`, so that none of them can have the
address of a part of serve. `/` leads there.

From a checkout, `make build` builds the `serve` binary and `make run` starts
the server. Both enable high-color JAB encoding and decoding, as do
`make test` and `make static-html`. The tests also try the page in a real
browser if `SERVE_TEST_BROWSER` has the command of a Chromium, such as
`chromium`.

`make serve` builds and runs serve with all its [debug
features](#debug-features) on. Set `SERVE_RUN_DIR` to the directory that takes
the runs, in the environment or in a `.env` file in the checkout, which git
ignores. A relative path counts from the checkout. Each run gets a new directory
there, named by its start time, with the session log in `log/`. `diag/` and
`frames/` appear with the first record or frame. `SERVE_RUN_SCRIPT`, set in the
same places, is the script for `--run-script`. The target expects a TLS key and
certificate at `~/.config/serve/tls/key.pem` and `~/.config/serve/tls/cert.pem`.

Pass server flags after `webui`, for example
`serve webui --upload-limit 2GiB`.

- `--tls-cert` and `--tls-key` load a PEM certificate and matching private key
  for HTTPS; both are required together. Without them, Serve generates a
  temporary self-signed certificate in memory. Keep the private key outside
  the directory being served, and make sure the certificate covers the
  hostname or IP address clients use.
- `--upload-limit` maximum upload size, e.g. `500MB`, `2GiB` (`0` = unlimited)

## Debug features

Only a build with the `serve_debug` tag has these flags, and their addresses and
parts of the page. Each stores or shows what a transfer does, and is off until
its flag is set. `make serve` builds such a binary, `serve-debug`; elsewhere add
`serve_debug` to the tags of the build.

- `--browser-log` log browser scanner diagnostics
- `--store-frames` store scanned camera frames as lossless PNGs plus a
  `frames.jsonl` metadata log; the value is a filename prefix (trailing `/` for
  a directory)
- `--decoder-diag` take a receiving decoder's records and steer JAB streams,
  see [Decoder diagnostics](#decoder-diagnostics); the value is a filename
  prefix as for `--store-frames`
- `--run-script` lead hands-free test runs of a receiving app by a script, see
  [Hands-free runs](#hands-free-runs); needs `--decoder-diag`

Browser diagnostics and frame storage require enabling Developer mode in the
page settings as well as the corresponding server flag. The setting is stored
per browser origin.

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

An app can carry the page for devices that do not have the app. In a module
that requires serve, this writes a page that sends and receives JAB Codes only:

```sh
go run -tags=jabcode_non_iso_encode,jabcode_high_color \
  github.com/srlehn/serve/standalone -only-jab -o jab.html
```

Such a page starts to send as soon as a file is chosen, and goes on without its
server. Serve it over HTTPS, because a browser grants the camera and keeps the
screen on only for a secure page.

A file or a folder dropped anywhere on a standalone page is sent, a folder as a
`.tar.zst` archive.

The app can also tell the page how well it reads the codes on the screen. The
page then asks for `/reading?file_id=99f204ba` while it sends JAB Codes, tries
other settings, and stays with the best. Settings that the user has chosen stay
as they are. The answer needs `frames`, the number of codes decoded in the last
two seconds, 0 while the app has read nothing of this file, and `kib_per_s`,
what those codes held:

```json
{"frames": 38, "kib_per_s": 146.2}
```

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
- `fps` symbols per second, `0.1` to `60` (default `20` with 8 colors, `10` from
  64, and `15` otherwise); symbols are encoded on up to a quarter of the CPU
  cores, and a rate beyond what those keep up with sends each symbol as soon as
  it is ready
- `name` `0` sends the file's name and size only with the file itself. By
  default a stream also gives them from the start, in 0.2 % of its data, and a
  receiver shows them while it collects the file (default `1`)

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

## Decoder diagnostics

With `--decoder-diag`, a receiver posts its decoder's records to `/diag` in a
debug session: JSON lines, one object per camera frame tried, gzip-compressed
with `Content-Encoding: gzip` if it likes. A batch with a malformed record is
refused whole. Serve stores the records as sent in `<prefix><start>-decoder.jsonl`
and reads these keys:

- `file_id` and `seq`, the stream's file ID as 8 lowercase hex digits and the
  index of the code's first part, on a read code
- `seqs`, on a code of docked symbols that read only in part, the index of the
  first part of each symbol that did, so that only their parts are counted
- `capture_ms`, the camera frame's time in Unix milliseconds
- `outcome`, on a frame that was not read, where its decode stopped

Beside them, `<prefix><start>-display.jsonl` logs every JAB stream's `start`
with its settings, each `symbol` with the index of its first part as it goes
out, each `rate` change and the `end`, all with the time `t` in Unix
milliseconds.

Serve matches the reads to the symbols it sent and logs for each stream, per
measured window, the symbols shown, the reads, the new parts read a second and
in KiB/s, where unread frames stopped, and `offset_ms`, the least capture time
minus send time: the receiver's clock against serve's, plus the delay to the
screen.

A JAB stream whose request sets no `fps` is steered: it starts at the default
rate and rises while the new parts read a second rise, or falls if already the
first rise brings fewer, then settles on the best rate and logs it as its limit.
A window in which the receiver stopped capturing for a while does not set the
limit. In the page's developer settings an empty Symbols/s field leaves the rate
to serve and shows the rate on screen beside `default`. The page reads it once a
second from `/diag/rate?path=<path>`, with the stream's escaped path, as
`{"fps":6.25}`.

## Hands-free runs

With `--run-script FILE` serve leads a phone through test runs, to find the
settings that read best. Open `/run/` on the display, make it fullscreen and
start the run in the app. The phone is then only held at the screen: serve tells
it the settings of each step, waits until it has them, and shows the step's
codes. Between the steps one still code of the next step's kind lets the camera
settle.

```json
{
  "seconds": 6, "repeat": 2, "order": "mirror",
  "sender": {"colors": 32, "module": 8, "area": "236x131", "fps": 10},
  "phone": {"focus": "held"},
  "runs": [
    {"name": "rate", "vary": {"sender.fps": [8, 10, 12]}},
    {"name": "colors", "sets": [
      {"sender.colors": 16, "sender.module": 9, "sender.area": "209x115"},
      {"sender.colors": 32}
    ]}
  ]
}
```

- `sender` takes the settings of a `/jab/` request. `module`, `fps` and either
  `area` or `version` are required, as nothing may depend on the window. Unlike
  there, `module` may have a fraction, such as 5.5.
- `phone` takes whatever settings the app offers. A step that the phone or the
  screen cannot do is left out, and the run's log says why.
- `optional` lists settings of the phone, such as `["white_balance"]`, that a
  step goes on without if the phone does not offer or refuses them.
- `vary` shows every combination of its values, `sets` lists the combinations. A
  run may replace every value that the script sets for all.
- Each step is shown `repeat` times, in shuffled order. With `"order": "mirror"`
  every second pass goes the other way.
- `"capture": {"frames": 20}` asks the phone for pictures; needs
  `--store-frames`.

The script is read again before each run. Every join offers the next run, and
one that did not reach its end, or whose every step the phone refused, is
offered again. Between them the page, which calls them parts, says which one is
next and when all are done, what the phone refused, and whether it is too hot to
go on. `<prefix><start>-run.jsonl` beside the decoder's records logs the steps
with all settings, what the phone reports, and when each code was drawn. Each
step sends random bytes of its own, so the file ID in a record names the step.

An app can lead such runs too, with the package `handsfree`: it serves the page
and takes what the joining phone sends, and it needs no build tag.

### Over a USB cable

An iPhone also reaches serve over its cable while its Personal Hotspot is on.
Linux prefers a wired network, so the computer would then use the phone's mobile
data for everything else too. Where NetworkManager runs, this prevents it. Enter
it once, before turning the hotspot on:

```sh
nmcli connection add type ethernet con-name phone-usb ifname '*' \
  match.driver ipheth connection.autoconnect-priority 10 \
  ipv4.never-default yes ipv4.ignore-auto-dns yes \
  ipv6.never-default yes ipv6.ignore-auto-dns yes
```

The profile is for iPhones alone and leaves other networks as they are. With the
hotspot on, `nmcli device` lists it as `phone-usb`, and `ip route show default`
must not name the same device. `nmcli connection delete phone-usb` removes it.

## License

[MIT](LICENSE), Copyright (c) 2022, 2026 Simon Robin Lehn
