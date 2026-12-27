package fieldtest

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/srlehn/jabcode"
	"github.com/srlehn/serve/internal/barcodestream"
	"github.com/srlehn/serve/internal/runfile"
	"github.com/srlehn/serve/jabstream"
)

// videoRate is the pictures a second of a video. Players and screens show 30
// evenly, so the rate of a step has to divide it.
const videoRate = 30

// How long a code that tells the next step is on screen: at the start until a TV
// has taken away the bar that its player shows over the picture, at the end long
// enough to see that it is over, and between two steps until a phone has surely
// read it.
const (
	infoSecondsAtStart = 12
	infoSecondsAtEnd   = 5
	infoSecondsBetween = 1.5
)

// VideoOptions say what the player and the screen can take.
type VideoOptions struct {
	Size image.Point // of the picture
	// Codec is "h264" or "h265".
	Codec string
	// Limit is the most Mbit/s.
	Limit float64
	// Plain is for a receiver outside of a run, which passes over every code
	// with the mark of a test: then the steps have none, and all those that
	// tell the next step have it.
	Plain bool
}

// videoInfo is the content of the code before a step and after the last one,
// whose Step is one more than Of. A phone knows from it what it is about to
// measure without a connection. A receiver passes over names it does not know.
type videoInfo struct {
	Version int            `json:"serve_test"`
	List    string         `json:"list"`
	Step    int            `json:"step"`
	Of      int            `json:"of"`
	Show    map[string]any `json:"show,omitempty"`
	FileID  string         `json:"file_id,omitempty"`
	Seconds float64        `json:"seconds,omitempty"`
	Video   struct {
		Codec string `json:"codec"`
		FPS   int    `json:"fps"`
	} `json:"video"`
	// Join lists addresses to connect to. A video has none.
	Join []string `json:"join"`
}

// videoStep is a step as the video shows it. It lasts as long as its whole codes
// do. A script can have a thousand, so what is large of one, its file and its
// codes, is made only for as long as it is needed.
type videoStep struct {
	runCase
	seed   runfile.Seed
	fileID uint32
	rate   float64 // KiB/s
	codes  int
	each   int // the pictures that a code stays
}

func (s videoStep) stream() (*jabstream.Stream, error) {
	return s.runCase.stream(s.seed, defaultRunLimits.bytes)
}

// shot is a code and how many pictures it stays.
type shot struct {
	code     *image.Paletted // with one pixel for each module
	sealed   []byte
	module   int
	pictures int
}

func (s shot) seconds() float64 { return float64(s.pictures) / videoRate }

// WriteVideo writes the only run of a script as a video for a screen that no
// serve can reach. Compression costs colors, so it reads each code again once it
// is compressed, and leaves out the steps that have one it cannot read. log takes
// a line for each step.
func WriteVideo(ctx context.Context, script []byte, target string, options VideoOptions, log func(format string, args ...any)) error {
	list, steps, err := videoSteps(script, options)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(target), `.testvideo-`)
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	// Every code begins with a picture that needs no other one, so parts that
	// are made side by side go together without making them again.
	encode := func(parts int, name string, part func(i int) ([]shot, error)) (whole []bool, err error) {
		ctx, stop := context.WithCancelCause(ctx)
		defer stop(nil)
		whole = make([]bool, parts)
		atOnce := make(chan struct{}, max(1, runtime.GOMAXPROCS(0)/encoderThreads))
		var work sync.WaitGroup
		for i := range whole {
			atOnce <- struct{}{}
			if ctx.Err() != nil {
				break
			}
			work.Go(func() {
				defer func() { <-atOnce }()
				shots, err := part(i)
				if err == nil {
					whole[i], err = writePart(ctx, shots, filepath.Join(dir, fmt.Sprintf(name, i)), options)
				}
				if err != nil {
					stop(err)
				}
			})
		}
		work.Wait()
		return whole, context.Cause(ctx)
	}
	survives, err := encode(len(steps), `step-%d.mp4`, func(i int) ([]shot, error) { return steps[i].shots(ctx) })
	if err != nil {
		return err
	}
	var left []videoStep
	var files []string
	for i, step := range steps {
		if survives[i] {
			left, files = append(left, step), append(files, fmt.Sprintf(`step-%d.mp4`, i))
			continue
		}
		log(`left out, as it has a code that does not survive: %v`, step.Shown)
	}
	if len(left) == 0 {
		return errors.New(`no step survives the compression`)
	}
	infos, err := infoShots(list, left, options)
	if err != nil {
		return err
	}
	if survives, err = encode(len(infos), `info-%d.mp4`, func(i int) ([]shot, error) { return infos[i], nil }); err != nil {
		return err
	}
	if slices.Contains(survives, false) {
		return errors.New(`the codes that tell the steps do not survive the compression`)
	}
	order, at := `file info-0.mp4`+"\n", infos[0][0].seconds()
	for i, step := range left {
		log(`step %d at %.1f s: file_id %08x, %v, %dx%d pixels, %d codes, %.0f KiB/s`, i+1, at, step.fileID, step.Shown, step.Needs[0], step.Needs[1], step.codes, step.rate)
		order += fmt.Sprintf("file %s\nfile info-%d.mp4\n", files[i], i+1)
		at += step.Seconds + infos[i+1][0].seconds()
	}
	log(`ends at %.1f s`, at)
	joined := filepath.Join(dir, `order`)
	if err := os.WriteFile(joined, []byte(order), 0o600); err != nil {
		return err
	}
	return ffmpeg(ctx, nil, `-f`, `concat`, `-i`, joined, `-c`, `copy`, `-tag:v`, tags[options.Codec], `-movflags`, `+faststart`, target)
}

// writePart writes a part of the video and tells whether all of its codes can be
// read from it.
func writePart(ctx context.Context, shots []shot, target string, options VideoOptions) (whole bool, err error) {
	switch err := encodeEvenly(ctx, shots, target, options); err {
	case nil:
		return readVideo(ctx, shots, target, options.Size)
	case errTooMuch:
		return false, nil
	default:
		return false, err
	}
}

// tags are the names of the codecs in an MP4 file. Some players take H.265 only
// by this one.
var tags = map[string]string{`h264`: `avc1`, `h265`: `hvc1`}

func videoSteps(script []byte, options VideoOptions) (list string, steps []videoStep, err error) {
	plans, err := parseRunScript(script)
	if err != nil {
		return ``, nil, err
	}
	if len(plans) != 1 {
		return ``, nil, errors.New(`a video has one run, and the script has more`)
	}
	plan := plans[0]
	for n := range plan.repeat * len(plan.cases) {
		// in the order of the script, as nothing can shuffle a video later
		i := n % len(plan.cases)
		if plan.mirror && n/len(plan.cases)%2 == 1 {
			i = len(plan.cases) - 1 - i
		}
		step := videoStep{runCase: plan.cases[i]}
		fail := func(format string, args ...any) (string, []videoStep, error) {
			return ``, nil, fmt.Errorf(`step %d, %v: %s`, n+1, step.Shown, fmt.Sprintf(format, args...))
		}
		if step.byPage || len(step.Phone) > 0 || step.Frames > 0 {
			return fail(`a video has no page and tells a phone no settings`)
		}
		// the color of four pixels is one in a video, and a module must not
		// share it with the next
		if step.module != math.Trunc(step.module) || int(step.module)%2 != 0 {
			return fail(`module must be an even number of pixels`)
		}
		step.marked = !options.Plain
		// the same in every video of the list, so that a phone knows the step
		sender, err := json.Marshal(step.Shown)
		if err != nil {
			return ``, nil, err
		}
		step.seed = runfile.Seed(sha256.Sum256(fmt.Appendf(nil, "%s\n%d\n%s", plan.name, n, sender)))
		stream, err := step.stream()
		if err != nil {
			return fail(`%v`, err)
		}
		step.each = int(math.Round(videoRate / stream.FPS()))
		if step.each < 1 || math.Abs(float64(step.each)*stream.FPS()-videoRate) > 1e-6 {
			return fail(`fps must divide %d`, videoRate)
		}
		step.fileID = stream.FileID()
		step.rate = float64(stream.PartsPerFrame()*barcodestream.PartLen) * stream.FPS() / 1024
		step.codes = max(int(math.Round(step.Seconds*stream.FPS())), 1)
		step.Seconds = float64(step.codes*step.each) / videoRate
		if !fitsVideo(image.Pt(step.Needs[0], step.Needs[1]), int(step.module), options.Size) {
			return fail(`its %dx%d pixels do not fit`, step.Needs[0], step.Needs[1])
		}
		steps = append(steps, step)
	}
	return plan.name, steps, nil
}

// fitsVideo tells whether a code fits the inner 90 % of the picture, as a TV may
// cut off the edges, with some modules of the background on every side.
func fitsVideo(code image.Point, module int, size image.Point) bool {
	const beside = 2 * 4
	return code.X*10 <= size.X*9 && code.Y*10 <= size.Y*9 && code.X+beside*module <= size.X && code.Y+beside*module <= size.Y
}

func (s videoStep) shots(ctx context.Context) (shots []shot, err error) {
	stream, err := s.stream()
	if err != nil {
		return nil, err
	}
	for _, sealed := range stream.FrameBytesFrom(0) {
		shots = append(shots, shot{nil, bytes.Clone(sealed), int(s.module), s.each})
		if len(shots) == s.codes {
			break
		}
	}
	i := 0
	for code, err := range stream.Codes(ctx, 0, runtime.GOMAXPROCS(0)) {
		if err != nil {
			return nil, err
		}
		shots[i].code = code.Modules
		if i++; i == len(shots) {
			return shots, nil
		}
	}
	return nil, errors.Join(errors.New(`a step has too few codes`), ctx.Err())
}

// infoShots returns the code before each step and the one after the last, each
// as a part of the video.
func infoShots(list string, steps []videoStep, options VideoOptions) (parts [][]shot, err error) {
	for n := range len(steps) + 1 {
		info := videoInfo{Version: 1, List: list, Step: n + 1, Of: len(steps), Join: []string{}}
		info.Video.Codec, info.Video.FPS = options.Codec, videoRate
		seconds := infoSecondsBetween
		switch n {
		case 0:
			seconds = infoSecondsAtStart
		case len(steps):
			seconds = infoSecondsAtEnd
		}
		if n < len(steps) {
			step := steps[n]
			info.Show = map[string]any{}
			for _, name := range []string{`colors`, `ecc`, `module`, `fps`, `area`, `version`} {
				if value, ok := step.Shown[name]; ok {
					info.Show[name] = value
				}
			}
			info.FileID, info.Seconds = fmt.Sprintf(`%08x`, step.fileID), step.Seconds
		}
		// Only the first one starts a run. A receiver of files, which passes
		// over marked ones, would keep each of the others as well.
		next, err := infoShot(info, options.Plain || n > 0, options.Size)
		if err != nil {
			return nil, err
		}
		next.pictures = int(seconds * videoRate)
		parts = append(parts, []shot{next})
	}
	return parts, nil
}

// infoShot makes the code of info as easy to read as can be: one symbol, as
// few and as large modules as possible.
func infoShot(info videoInfo, marked bool, size image.Point) (shot, error) {
	content, err := json.Marshal(info)
	if err != nil {
		return shot{}, err
	}
	for version := 1; version <= 32; version++ {
		stream, err := jabstream.Encode(`test.json`, content, &jabstream.Options{Fountain: true, Still: true, Test: marked,
			Plan: jabstream.Plan{Colors: 8, ECC: 3, Version: version}})
		if err != nil || !stream.Still() {
			continue
		}
		modules := stream.ImageDimensions().Div(stream.Options().ModulePx)
		for module := size.Y / modules.Y &^ 1; module > 0; module -= 2 {
			if !fitsVideo(modules.Mul(module), module, size) {
				continue
			}
			for sealed := range stream.FrameBytes() {
				code, err := stream.Modules(sealed)
				return shot{code: code, sealed: bytes.Clone(sealed), module: module}, err
			}
		}
	}
	return shot{}, errors.New(`the code that tells a step has no room`)
}

var errTooMuch = errors.New(`no quality stays within the limit`)

// encodeEvenly encodes the shots with the best quality that is the same for all
// and stays within the limit. With a fixed rate, or a quality cut off at the
// limit, single codes get too little to be read.
func encodeEvenly(ctx context.Context, shots []shot, target string, options VideoOptions) error {
	sample := shots[:min(len(shots), 6)]
	if shots[0].pictures >= videoRate {
		return encodeVideo(ctx, shots, target, options, 14) // a code that stays costs little
	}
	const best, worst = 12, 52 // the formats end at 51
	var failed error
	fits := func(shots []shot, file string, quantizer int) bool {
		if failed != nil {
			return true
		}
		if failed = encodeVideo(ctx, shots, file, options, quantizer); failed != nil {
			return true
		}
		info, err := os.Stat(file)
		if err != nil {
			failed = err
			return true
		}
		seconds := float64(len(shots)) * shots[0].seconds()
		return float64(info.Size())*8/1e6/seconds <= options.Limit
	}
	// The codes are all about as hard to compress, so a few tell the quality.
	quantizer := best + sort.Search(worst-best, func(i int) bool {
		return fits(sample, fmt.Sprintf(`%s.%d.mp4`, target, best+i), best+i)
	})
	for ; failed == nil && quantizer <= worst; quantizer++ {
		if quantizer == worst {
			// Held to the limit, an encoder drops parts of a picture, which
			// the correction of a code can often make up for.
			quantizer = atLimit
		}
		if fits(shots, target, quantizer) {
			return failed
		}
		if failed = os.Remove(target); quantizer == atLimit {
			break
		}
	}
	if failed != nil {
		return failed
	}
	return errTooMuch
}

// atLimit in place of a quantizer lets the encoder take what the limit allows.
const atLimit = -1

// encoderThreads is how many processors an encoder keeps busy.
const encoderThreads = 2

func encodeVideo(ctx context.Context, shots []shot, target string, options VideoOptions, quantizer int) error {
	// a picture that needs no other one begins each code, as what is left of the
	// code before would be noise in it
	var keys []string
	at := 0
	for _, s := range shots {
		keys = append(keys, strconv.FormatFloat(float64(at)/videoRate, 'f', 6, 64))
		at += s.pictures
	}
	args := []string{`-f`, `rawvideo`, `-pix_fmt`, `yuv420p`, `-color_range`, `tv`, `-video_size`, fmt.Sprintf(`%dx%d`, options.Size.X, options.Size.Y), `-framerate`, strconv.Itoa(videoRate), `-i`, `pipe:0`,
		`-colorspace`, `bt709`, `-color_primaries`, `bt709`, `-color_trc`, `bt709`, `-color_range`, `tv`, `-threads`, strconv.Itoa(encoderThreads), `-video_track_timescale`, `90000`,
		`-force_key_frames`, strings.Join(keys, `,`), `-forced-idr`, `1`, `-bf`, `0`, `-g`, `999999`}
	// a buffer that short leaves no code the bits of the next ones
	kbit := int(options.Limit * 950)
	switch options.Codec {
	case `h264`:
		args = append(args, `-c:v`, `libx264`, `-profile:v`, `high`, `-preset`, `medium`, `-sc_threshold`, `0`)
		if quantizer == atLimit {
			args = append(args, `-crf`, `16`, `-maxrate`, fmt.Sprintf(`%dk`, kbit), `-bufsize`, fmt.Sprintf(`%dk`, kbit/5))
		} else {
			args = append(args, `-qp`, strconv.Itoa(quantizer))
		}
	case `h265`:
		quality := fmt.Sprintf(`qp=%d`, quantizer)
		if quantizer == atLimit {
			quality = fmt.Sprintf(`crf=16:vbv-maxrate=%d:vbv-bufsize=%d`, kbit, kbit/5)
		}
		args = append(args, `-c:v`, `libx265`, `-preset`, `fast`, `-x265-params`, fmt.Sprintf(`scenecut=0:log-level=error:pools=%d:%s`, encoderThreads, quality))
	default:
		return fmt.Errorf(`codec must be h264 or h265, not %q`, options.Codec)
	}
	return ffmpeg(ctx, func(w io.Writer) error {
		picture := make([]byte, options.Size.X*options.Size.Y*3/2)
		for _, s := range shots {
			s.draw(picture, options.Size)
			for range s.pictures {
				if _, err := w.Write(picture); err != nil {
					return err
				}
			}
		}
		return nil
	}, append(args, target)...)
}

// ffmpeg runs it with what write gives it, if that is not nil.
func ffmpeg(ctx context.Context, write func(io.Writer) error, args ...string) error {
	cmd := exec.CommandContext(ctx, `ffmpeg`, append([]string{`-hide_banner`, `-loglevel`, `error`, `-n`}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	var writeErr error
	if write == nil {
		writeErr = cmd.Run()
	} else {
		stdin, err := cmd.StdinPipe()
		if err != nil {
			return err
		}
		if err := cmd.Start(); err != nil {
			return err
		}
		writeErr = write(stdin)
		writeErr = errors.Join(writeErr, stdin.Close(), cmd.Wait())
	}
	if writeErr != nil {
		return fmt.Errorf(`ffmpeg: %w: %s`, writeErr, oneLine(stderr.String()))
	}
	return nil
}

// draw draws the code in the middle of a gray picture. Black or white beside
// the code would cost readings. The modules begin where the blocks of the codecs
// do: a block that is all of one module costs a small part of one with an edge.
func (s shot) draw(picture []byte, size image.Point) {
	pixels := size.X * size.Y
	gray := inVideo(color.Gray{128})
	for i := range picture {
		picture[i] = gray[min(i/pixels, 1)]
	}
	modules := s.code.Rect.Size()
	corner := size.Sub(modules.Mul(s.module)).Div(2)
	corner.X, corner.Y = corner.X&^15, corner.Y&^15
	palette := make([][3]byte, len(s.code.Palette))
	for i, c := range s.code.Palette {
		palette[i] = inVideo(c)
	}
	// the brightness of each pixel, then twice a color of each four
	at := 0
	for plane := range 3 {
		scale := min(plane, 1) + 1
		width, module := size.X/scale, s.module/scale
		row := make([]byte, 0, modules.X*module)
		for y := range modules.Y {
			row = row[:0]
			for _, index := range s.code.Pix[y*s.code.Stride:][:modules.X] {
				for range module {
					row = append(row, palette[index][plane])
				}
			}
			for line := range module {
				copy(picture[at+(corner.Y/scale+y*module+line)*width+corner.X/scale:], row)
			}
		}
		at += width * (size.Y / scale)
	}
}

// inVideo returns a color as videos of this size have it, by BT.709 and with the
// narrow range.
func inVideo(c color.Color) [3]byte {
	r16, g16, b16, _ := c.RGBA()
	r, g, b := float64(r16)/65535, float64(g16)/65535, float64(b16)/65535
	y := 0.2126*r + 0.7152*g + 0.0722*b
	return [3]byte{
		byte(math.Round(16 + 219*y)),
		byte(math.Round(128 + 224*(b-y)/1.8556)),
		byte(math.Round(128 + 224*(r-y)/1.5748)),
	}
}

// decoders limits how many codes are read at once, as each keeps a processor and
// a picture.
var decoders = make(chan struct{}, runtime.GOMAXPROCS(0))

// readVideo reads each code again on its first picture, and tells whether all
// were whole.
func readVideo(ctx context.Context, shots []shot, target string, size image.Point) (whole bool, err error) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	cmd := exec.CommandContext(ctx, `ffmpeg`, `-hide_banner`, `-loglevel`, `error`, `-i`, target,
		`-vf`, `scale=in_color_matrix=bt709:in_range=tv:flags=accurate_rnd+full_chroma_int+full_chroma_inp,format=rgba`, `-f`, `rawvideo`, `pipe:1`)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false, err
	}
	if err := cmd.Start(); err != nil {
		return false, err
	}
	defer cmd.Wait()
	defer stop()
	in := bufio.NewReaderSize(stdout, 1<<20)
	var work sync.WaitGroup
	defer work.Wait()
	var lost atomic.Bool
	for _, s := range shots {
		decoders <- struct{}{}
		picture := image.NewRGBA(image.Rectangle{Max: size})
		if _, err = io.ReadFull(in, picture.Pix); err == nil {
			_, err = io.CopyN(io.Discard, in, int64(s.pictures-1)*int64(len(picture.Pix)))
		}
		if err != nil || lost.Load() {
			<-decoders
			break
		}
		work.Go(func() {
			defer func() { <-decoders }()
			message, err := jabcode.NewStream().DecodeMessage(picture)
			if err != nil || !bytes.Equal(message.Data, s.sealed) {
				lost.Store(true)
			}
		})
	}
	if err != nil {
		return false, fmt.Errorf(`the video ends too early: %w`, err)
	}
	work.Wait()
	return !lost.Load(), nil
}
