# Developing serve

The [README](README.md) describes how to use serve.

## Build and test

`make test` runs the tests. They also try the page in a real browser if
`SERVE_TEST_BROWSER` has the command of a Chromium, such as `chromium`.

`make serve` builds and runs serve with all its [debug
features](#debug-features) on. Set `SERVE_RUN_DIR` to the directory that takes
the runs, in the environment or in a `.env` file in the checkout, which git
ignores. A relative path counts from the checkout. Each run gets a new directory
there, named by its start time, with the session log in `log/`. `diag/` and
`frames/` appear with the first record or frame. `SERVE_RUN_SCRIPT`, set in the
same places, is the script for `--run-script`, and `SERVE_RUN_LISTS` the
directory for `--run-lists`. `SERVE_DIR`, set there too, is the directory to
serve. Without it that is the checkout, where anyone who reaches serve can
replace any file, also those that the next `make` runs. `SERVE_UPLOAD_DIR`, also
set there, takes the results of runs that an app led itself, and other uploads
that name no folder. The target creates it. It expects a TLS key and certificate
at `~/.config/serve/tls/key.pem` and `~/.config/serve/tls/cert.pem`.

## Debug features

Only a build with the `serve_debug` tag has these flags, and their addresses and
parts of the page. Each stores or shows what a transfer does, and is off until
its flag is set. `make serve` builds such a binary, `serve-debug`; elsewhere add
`serve_debug` to the tags of the build.

- `--browser-log` log browser scanner diagnostics
- `--store-frames` store scanned camera frames as lossless PNGs plus a
  `frames.jsonl` metadata log; the value is a filename prefix (trailing `/` for
  a directory). A phone that measures distances can send them too, with
  `kind=depth`: a gray PNG of 16 bits in millimeters, 0 where nothing was
  measured, with the `seq` of the camera's picture of the same moment
- `--decoder-diag` take a receiving decoder's records and steer JAB streams,
  see [Decoder diagnostics](#decoder-diagnostics); the value is a filename
  prefix as for `--store-frames`
- `--run-script` lead test runs of a receiving app by a script, see
  [Test runs](#test-runs); needs `--decoder-diag`
- `--run-lists` offer the scripts in a directory to an app that leads such runs
  itself

Browser diagnostics and frame storage require enabling Developer mode in the
page settings as well as the corresponding server flag. The setting is stored
per browser origin.

## Decoder diagnostics

With `--decoder-diag`, a receiver posts its decoder's records to `/diag` in a
debug session: JSON lines, one object per camera frame tried, gzip-compressed
with `Content-Encoding: gzip` if it likes. A batch with a malformed record is
refused whole. Serve stores the records in `<prefix><start>-decoder.jsonl` and
reads these keys:

- `file_id` and `seq`, the stream's file ID as 8 lowercase hex digits and the
  index of the first part that was read, on a read code
- `seqs`, on a code of docked symbols that read only in part, the index of the
  first part of each symbol that did, so that only their parts are counted. They
  can be of two codes, if the display changed while the picture was taken
- `capture_ms`, the camera frame's time in Unix milliseconds
- `outcome`, on a frame that was not read, where its decode stopped
- `step`, in a test run. If a record with it names a file that no run has
  shown, the code was of somebody else. Then serve stores only `step`,
  `capture_ms` and the outcome `foreign`

Serve stores what `internal/fieldtest/fields.go` lists and nothing else, as the phone
may be somebody else's. The log names each key that was left out once, so a new
one of an app needs a place in that list, also one inside of an object. The same
holds for what a phone reports in a test run. Texts are stored as the phone wrote
them, and so are the messages that a page or an app sends for the log, but
without network addresses. No file and no line of the log has the network
address of another device, and of a browser only its name, its system and their
main versions are kept.

A picture for `--store-frames` that names a `step` and a file which no run has
shown gets the status 409 and is not stored. Serve can tell so only for those
taken since it was started. The older ones it takes, as the app has looked at them
too.

Beside them, `<prefix><start>-display.jsonl` logs every JAB stream's `start`
with its settings, each `symbol` with the index of its first part as it goes
out, each `rate` change and the `end`, all with the time `t` in Unix
milliseconds. In a test run its `module` is the next whole number of
pixels; the size on screen is in the run's own log.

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

## Settings of an open sender

The page adds `send`, a number of its own for each sender that it opens, to its
requests for codes. Requests for the same file with the same `send` share what was
compressed for the first of them, so that a change of settings needs no wait and
the sender goes on with the file as it was, also if that has changed or is gone.
serve keeps this for the last few senders. A sender opened before those gets the
file as it is by then.

## Diagnostics of a received file

In Developer mode, the page that receives a file offers its diagnostics beside
the file: a text file with a line of JSON for each camera frame, which says what
the decoder made of it and how long that took. It holds no pictures, of other
files that the camera saw only the times with the outcome `foreign`, and of the
browser only its name, its system and their main versions. This needs no server,
so it works in the one-file page too.

## Test runs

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
  there, `module` may have a fraction, such as 5.5. `"encoder": "page"` lets
  the page make the codes of a step itself, see below.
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

The page keeps its screen on for a run and lets it turn off again once all parts
are done or none has begun for a while. It stores nothing on its device, and the
log has what the browser tells of that: the size of the screen, its colors, HDR,
the number of processor cores, the model, and whether the page may keep the
screen on.

What provides the codes logs with the `result` of each step how busy it was. Any
serve or app that leads the runs has `process_cpu_ms`, its own processor time.
On Linux `cpu_busy` is the share of all processors that was in use, and
`cpu_wait_ms` for how long a program had to wait for one. `provider` has what an
app tells of its device, at the begin and at the end of the step.

An app can lead such runs too, with the package `testrun`: it serves the page
and takes what the joining phone sends, and it needs no build tag. The page may
then be open in the browser of another phone. If the app hands over the one-file
page of the command `standalone`, the steps with `"encoder": "page"` use the
sender in it: the page gets the seed of the step's file in place of codes, and
makes the codes on its own device. So none has to cross the network in time, and
the phone that reads them does not make them as well. The log then has the time
that each code took to make, and in `no_gpu` why the processor made them, which
is empty if the GPU did. The display log has only the start and the end of such a
stream: the code at place `n` begins with part `n` times `parts`. serve itself
has no such page and leaves these steps out.

A phone without the app can be the one that reads: its browser opens
`/run/scan`, over HTTPS as it needs the camera, and joins the run by itself. The
page that shows the codes has the QR code of that address if it is opened as
`/run/?browser`, also over HTTPS. The phone reads with the WebAssembly scanner
of the normal page, here with that of the one-file page if an app leads the run,
and sends the decoder's records like an app. It is meant for anyone's phone: it
says first what it does, sends no picture and stores nothing, and turns the
camera off when the run is over, when the page is left, and after ten minutes in
any case. A script can set for it, under `phone`:

- `in_flight`: how many pictures are decoded at once, 1 or 2. Without it 1, as in
  the normal page.
- `decode_side`: the longer side in pixels to which a camera picture is made
  smaller before it is decoded, 320 to 1920. Without it 1024, as in the normal
  page.
- `zoom`: that of the camera, where the browser offers it.

Other settings of the phone a browser does not offer, so a script for both an app
and a browser names them in `optional`.

An app that leads runs can take scripts along from a serve with `--run-lists
DIR`: `GET /run/lists` answers with each `DIR/NAME.json` as an entry `{"name":
"NAME", "script": {...}}` of the array `lists`, read anew each time.

### As a video

For a screen that no serve can reach, such as a TV that plays from a USB stick,
a script with a single run becomes a video. This needs `ffmpeg`:

```sh
go run ./internal/fieldtest/testvideo -codec h265 -mbit 38 -width 3840 \
  -height 2160 SCRIPT.json OUTPUT.mp4
```

- Every code is read again once it is compressed. A step with one that the
  compression spoiled is left out, and the output says so.
- A code shows before each step what comes next, and one more ends the video.
- `fps` has to divide 30, and `module` has to be even. Modules of 8 or 16 pixels
  compress best, as they fill whole blocks of the codecs.
- `phone` settings are refused, as a video cannot tell them to a phone.
- With `-plain` a receiver outside of a run takes the steps as ordinary files.

### Over a USB cable

An app on an iPhone that has the package `usblink` in it reaches serve over the
cable, also without a network. Nothing has to be set up or switched on: with
`--decoder-diag` serve looks for such an app on every iPhone that `usbmuxd`
lists, and logs when it finds one. `usbmuxd` runs where the computer can already
work with an iPhone over the cable, and the phone has to trust the computer. If
serve does not find the app, unlock the phone and plug it in again.

Both ends notice within about three seconds when the cable falls silent. The
app's requests over it fail then, and it can take the network. An app and a serve
from before and after that was added do not find each other over the cable.

serve opens the connections, as `usbmuxd` offers no other direction, and the app
sends its requests on them. Those of runs, records, pictures, logs and lists are
the same as over the network. The served files are not there, and `/upload` takes
only ZIP files, such as the results of runs that the app led itself, into the
folder of `--upload-dir` or else the served one, and never replaces one: any app
on the phone could take the place of the right one.

An Android phone with USB debugging needs no package. After
`adb reverse tcp:8000 tcp:8000` it reaches serve at `http://127.0.0.1:8000/`
until it is unplugged.

## Pictures on a phone without serve

Where no serve takes the camera pictures of a test, an app has room for only a
few. The package `framekeep` tells it which ones to give up, so that rare failures
stay whenever they come, and the pictures of different phones can be compared. The
app keeps the files, and the diagnostics of all frames.

## The page in an app

An app can carry the page for devices that do not have the app. In a module
that requires serve, this writes a page that sends and receives JAB Codes only:

```sh
go run -tags=jabcode_non_iso_encode,jabcode_high_color \
  github.com/srlehn/serve/standalone -only-jab -o jab.html
```

Such a page starts to send as soon as a file is chosen, and goes on without its
server. It makes JAB Codes on the GPU if the browser has WebGPU, and on the
processor otherwise. Serve it over HTTPS, because a browser grants the camera
and keeps the screen on only for a secure page.

The app can also tell the page how well it reads the codes on the screen. The
page then asks for `/reading?file_id=99f204ba` while it sends JAB Codes, tries
other settings, and stays with the best. Settings that the user has chosen stay
as they are. The answer is about the last two seconds: how many codes of this
file the app has read `whole`, how many in part, and what they held:

```json
{"whole": 35, "partial": 2, "kib_per_s": 146.2}
```
