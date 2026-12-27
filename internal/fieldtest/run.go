package fieldtest

import (
	"context"
	crand "crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"maps"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/srlehn/serve/internal/modulestream"
	"github.com/srlehn/serve/internal/runfile"
	"github.com/srlehn/serve/internal/webui"
	"github.com/srlehn/serve/jabstream"
)

var (
	//go:embed run.html
	runPage []byte
	//go:embed scan.html
	scanPage []byte
)

const (
	RunPath = `/run/`

	// maxRunSeconds and maxRunSteps bound what a mistyped script asks of
	// the person who holds the phone.
	maxRunSeconds = 600
	maxRunSteps   = 1000

	maxRunBody = 64 << 10
	runPoll    = 25 * time.Second
)

// runLimits are how long a run waits, and how much it sends.
type runLimits struct {
	// bytes is the size of a step's file for each fileSeconds of it. It is
	// more than a phone reads in that time, because a file read to its end
	// would end the step.
	bytes       int
	fileSeconds float64
	// silence ends a run whose phone asks for nothing.
	silence time.Duration
	// showWait is how long a step waits for its first code on screen.
	showWait time.Duration
	// displayGone is how long after its last request the page counts as
	// open: it asks for the next codes as soon as it has an answer.
	displayGone time.Duration
	// encoderWait is how long a join waits for a page that still loads its
	// encoder. The apps give up on an answer after ten seconds.
	encoderWait time.Duration
}

var defaultRunLimits = runLimits{bytes: 4 << 20, fileSeconds: 30, silence: time.Minute, showWait: 5 * time.Second, displayGone: 3 * time.Second, encoderWait: 8 * time.Second}

// runSettings are what a script sets for all its runs and each run for
// itself.
type runSettings struct {
	Seconds float64        `json:"seconds"`
	Repeat  int            `json:"repeat"`
	Order   string         `json:"order"`
	Sender  map[string]any `json:"sender"`
	Phone   map[string]any `json:"phone"`
	// Optional names settings of the phone that a step can do without.
	Optional []string `json:"optional"`
	Capture  struct {
		Frames int `json:"frames"`
	} `json:"capture"`
}

// runPlan is one run of a script: its cases are each shown repeat times.
type runPlan struct {
	name   string
	cases  []runCase
	repeat int
	mirror bool
}

// runCase is one combination of the settings that a run varies.
type runCase struct {
	Seconds float64        `json:"seconds"`
	Sender  url.Values     `json:"-"`
	Shown   map[string]any `json:"sender"`
	Phone   map[string]any `json:"phone"`
	// Optional is as in runSettings.
	Optional []string `json:"optional,omitempty"`
	Frames   int      `json:"frames,omitempty"`
	// Needs is the size of its codes in pixels of the screen.
	Needs [2]int `json:"needs"`

	// module is the pixels of the screen per module. With a fraction some
	// modules are a pixel wider than others. Whole sizes alone are too far
	// apart to find the smallest one that a phone reads.
	module float64
	// marked is set for a phone that takes codes with the mark of a test run.
	marked bool
	// byPage leaves the encoding to the page, see Programs.
	byPage bool
}

// parseRunScript reads a script and tries every case, so that a mistake
// shows when serve starts and not when somebody holds a phone.
func parseRunScript(data []byte) ([]runPlan, error) {
	var script struct {
		runSettings
		Runs []struct {
			Name string `json:"name"`
			runSettings
			// Sets lists the cases, each by the settings it changes. Vary
			// lists values of single settings, and every combination of
			// them is a case. The keys are like "sender.fps".
			Sets []map[string]any `json:"sets"`
			Vary map[string][]any `json:"vary"`
		} `json:"runs"`
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if err := dec.Decode(&script); err != nil {
		return nil, err
	}
	if len(script.Runs) == 0 {
		return nil, errors.New(`the script has no runs`)
	}
	var plans []runPlan
	inUse := make(map[string]bool) // the phone's settings that the script names
	for _, run := range script.Runs {
		fail := func(err error) ([]runPlan, error) { return nil, fmt.Errorf(`run %q: %w`, run.Name, err) }
		tooMany := fmt.Errorf(`more than %d steps`, maxRunSteps)
		if !validRunName(run.Name) {
			return fail(errRunName)
		}
		// the name of the last run tells which one is next
		if slices.ContainsFunc(plans, func(p runPlan) bool { return p.name == run.Name }) {
			return fail(errors.New(`another run has this name`))
		}
		plan := runPlan{name: run.Name, repeat: max(run.Repeat, 0)}
		if plan.repeat == 0 {
			plan.repeat = max(script.Repeat, 1)
		}
		order := run.Order
		if order == `` {
			order = script.Order
		}
		switch order {
		case ``, `shuffle`:
		case `mirror`:
			plan.mirror = true
		default:
			return fail(fmt.Errorf(`order %q is neither "shuffle" nor "mirror"`, order))
		}
		base := runCase{Seconds: run.Seconds, Frames: run.Capture.Frames}
		if base.Seconds == 0 {
			base.Seconds = script.Seconds
		}
		if base.Frames == 0 {
			base.Frames = script.Capture.Frames
		}
		if inRange := base.Seconds >= 0.1 && base.Seconds <= maxRunSeconds; !inRange || base.Frames < 0 {
			return fail(fmt.Errorf(`a step needs 0.1 to %d seconds and no less than 0 frames`, maxRunSeconds))
		}
		base.Shown = merged(script.Sender, run.Sender)
		base.Phone = merged(script.Phone, run.Phone)
		if base.Optional = run.Optional; base.Optional == nil {
			base.Optional = script.Optional
		}
		plan.cases = []runCase{base}
		if len(run.Sets) > 0 {
			if len(run.Vary) > 0 {
				return fail(errors.New(`a run has sets or vary, not both`))
			}
			plan.cases = nil
			for _, set := range run.Sets {
				next := base
				for _, key := range slices.Sorted(maps.Keys(set)) {
					var err error
					if next, err = next.with(key, set[key]); err != nil {
						return fail(err)
					}
				}
				plan.cases = append(plan.cases, next)
			}
		}
		for _, key := range slices.Sorted(maps.Keys(run.Vary)) {
			if len(run.Vary[key]) > maxRunSteps/len(plan.cases) {
				return fail(tooMany)
			}
			var varied []runCase
			for _, c := range plan.cases {
				for _, value := range run.Vary[key] {
					next, err := c.with(key, value)
					if err != nil {
						return fail(err)
					}
					varied = append(varied, next)
				}
			}
			if plan.cases = varied; len(varied) == 0 {
				return fail(fmt.Errorf(`vary %q has no values`, key))
			}
		}
		if plan.repeat > maxRunSteps/max(len(plan.cases), 1) {
			return fail(tooMany)
		}
		for i := range plan.cases {
			if err := plan.cases[i].check(); err != nil {
				return fail(err)
			}
			for name := range plan.cases[i].Phone {
				inUse[name] = true
			}
		}
		plans = append(plans, plan)
	}
	for _, plan := range plans {
		for _, name := range plan.cases[0].Optional {
			if !inUse[name] {
				return nil, fmt.Errorf(`run %q: optional names %q, which the script never sets for the phone`, plan.name, name)
			}
		}
	}
	return plans, nil
}

// with returns the case with one setting changed, named like "phone.route".
func (c runCase) with(key string, value any) (runCase, error) {
	side, name, _ := strings.Cut(key, `.`)
	change := map[string]any{name: value}
	switch {
	case name != `` && side == `sender`:
		c.Shown = merged(c.Shown, change)
	case name != `` && side == `phone`:
		c.Phone = merged(c.Phone, change)
	default:
		return c, fmt.Errorf(`setting %q is not named like "sender.fps" or "phone.route"`, key)
	}
	return c, nil
}

func merged(base, over map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(over))
	maps.Copy(out, base)
	maps.Copy(out, over)
	return out
}

// check encodes a first code of the case. Its settings have the names and
// the values of a /jab/ request, but none may be left to a default that
// depends on the screen. encoder says who encodes, "serve" or "page".
func (c *runCase) check() error {
	c.Sender = make(url.Values)
	for name, value := range c.Shown {
		if name == `encoder` {
			if c.byPage = value == `page`; !c.byPage && value != `serve` {
				return fmt.Errorf(`encoder is "serve" or "page", not %q`, fmt.Sprint(value))
			}
			continue
		}
		if !slices.Contains([]string{`colors`, `ecc`, `version`, `area`, `single`, `quiet`, `module`, `fps`}, name) {
			return fmt.Errorf(`unknown sender setting %q`, name)
		}
		c.Sender.Set(name, fmt.Sprint(value))
	}
	if !c.Sender.Has(`module`) || !c.Sender.Has(`fps`) || c.Sender.Has(`area`) == c.Sender.Has(`version`) {
		return errors.New(`the sender needs module, fps and either area or version`)
	}
	var err error
	c.module, err = strconv.ParseFloat(c.Sender.Get(`module`), 64)
	if inRange := c.module >= 1 && c.module <= webui.MaxShownModulePx; err != nil || !inRange {
		return fmt.Errorf(`module must be a number from 1 to %d`, webui.MaxShownModulePx)
	}
	// The page draws the modules. The stream's own pictures have whole
	// pixels only, so it and its log get the next larger size.
	whole := int(math.Ceil(c.module))
	c.Sender.Set(`module`, strconv.Itoa(whole))
	st, err := c.stream(runfile.Seed{}, 1)
	if err != nil {
		return err
	}
	size := st.ImageDimensions().Div(whole)
	c.Needs = [2]int{int(math.Ceil(float64(size.X) * c.module)), int(math.Ceil(float64(size.Y) * c.module))}
	return nil
}

// stream encodes a file of size bytes with the settings of the case. With a
// new seed no receiver has seen it.
func (c *runCase) stream(seed runfile.Seed, size int) (*jabstream.Stream, error) {
	options, err := webui.JABOptions(c.Sender, webui.MaxShownModulePx)
	if err != nil {
		return nil, err
	}
	options.Still = false
	options.Test = c.marked
	data, err := seed.Bytes(size)
	if err != nil {
		return nil, err
	}
	return jabstream.Encode(runfile.Name, data, options)
}

func newSeed() (seed runfile.Seed) {
	crand.Read(seed[:])
	return seed
}

// order lists the cases of a run as they are shown. Each pass has every
// case once, shuffled. With mirror every second pass goes the other way, so
// that each case has the same mean place in the run and a hand that tires
// favors none.
func (p runPlan) order(seed uint64) []int {
	random := rand.New(rand.NewPCG(seed, 0))
	var steps, pass []int
	for i := range p.repeat {
		if p.mirror && i%2 == 1 {
			pass = slices.Clone(pass)
			slices.Reverse(pass)
		} else {
			pass = random.Perm(len(p.cases))
		}
		steps = append(steps, pass...)
	}
	return steps
}

// runOffer is a setting that a phone offers, by its values or its range.
type runOffer struct {
	Values []any    `json:"values"`
	Min    *float64 `json:"min"`
	Max    *float64 `json:"max"`
}

func (o runOffer) has(value any) bool {
	if o.Values != nil {
		return slices.ContainsFunc(o.Values, func(v any) bool { return fmt.Sprint(v) == fmt.Sprint(value) })
	}
	n, err := strconv.ParseFloat(fmt.Sprint(value), 64)
	return err == nil && !math.IsNaN(n) && (o.Min == nil || n >= *o.Min) && (o.Max == nil || n <= *o.Max)
}

// runPhone is what serve reads of a phone's join.
type runPhone struct {
	Settings map[string]runOffer `json:"settings"`
	Captures map[string]runOffer `json:"captures"`
	// MarkedTests tells that the phone takes codes with the mark of a test
	// run, which others pass over.
	MarkedTests bool `json:"marked_tests"`
}

// offeredBy returns the case without the optional settings that the phone does
// not offer.
func (c runCase) offeredBy(phone runPhone) runCase {
	c.Phone = maps.Clone(c.Phone)
	maps.DeleteFunc(c.Phone, func(name string, value any) bool {
		offer, ok := phone.Settings[name]
		return slices.Contains(c.Optional, name) && (!ok || !offer.has(value))
	})
	return c
}

// missing says why a phone and a display cannot do the case, or nothing.
func (c *runCase) missing(phone runPhone, display runDisplay, frameStore bool) string {
	for _, name := range slices.Sorted(maps.Keys(c.Phone)) {
		offer, ok := phone.Settings[name]
		if !ok {
			return fmt.Sprintf(`the phone does not offer %s`, name)
		}
		if !offer.has(c.Phone[name]) {
			return fmt.Sprintf(`the phone does not offer %s=%v`, name, c.Phone[name])
		}
	}
	if c.Frames > 0 {
		if !frameStore {
			return `pictures need --store-frames`
		}
		if offer, ok := phone.Captures[`frames`]; !ok || !offer.has(c.Frames) {
			return fmt.Sprintf(`the phone does not offer %d pictures`, c.Frames)
		}
	}
	if c.byPage && !display.Encoder {
		if display.EncoderError != `` {
			return `the page cannot make the codes: ` + display.EncoderError
		}
		return `the page has no encoder of its own, or has not loaded it yet`
	}
	if c.Needs[0] > display.Width || c.Needs[1] > display.Height {
		reason := fmt.Sprintf(`the code needs %dx%d pixels and the page has %dx%d`, c.Needs[0], c.Needs[1], display.Width, display.Height)
		if !display.Fullscreen {
			reason += `, as it is not fullscreen`
		} else if c.Needs[0] <= display.Height && c.Needs[1] <= display.Width {
			reason += `, it may fit with the screen turned`
		}
		return reason
	}
	return ``
}

// runDisplay is what the page reports of the screen it is on.
type runDisplay struct {
	Page       string  `json:"page"`
	Width      int     `json:"width"` // of the page, in pixels of the screen
	Height     int     `json:"height"`
	PixelRatio float64 `json:"pixel_ratio"`
	Hz         float64 `json:"hz"`
	// Fullscreen is also set where the browser has no such mode.
	Fullscreen bool   `json:"fullscreen"`
	Visible    bool   `json:"visible"`
	Browser    string `json:"browser"`
	// These narrow down the model of the device, which few browsers name.
	Screen     [2]int `json:"screen"` // all of it, in CSS pixels
	Cores      int    `json:"cores"`
	ColorGamut string `json:"color_gamut"`
	HDR        bool   `json:"hdr"`
	Model      string `json:"model"`
	// Awake is "held" while the page has the lock that keeps its screen on,
	// "app" where that is up to an app, "missing" where the browser has no
	// such lock, "released", or the name of the error that refused it.
	Awake string `json:"awake"`
	// Encoder says that the page can encode the codes itself.
	Encoder      bool   `json:"encoder"`
	EncoderError string `json:"encoder_error,omitempty"`
}

type runStep struct {
	runCase
	Step int `json:"step"`
	seed runfile.Seed
	size int // of the step's file
	// encoded holds the step's file, encoded while the still code before
	// the step is on screen.
	encoded func() (*jabstream.Stream, error)
	begun   *runShow
	cpu     cpuTimes // when it began
	load    any      // when it began, if there is a Conductor.Load
	over    bool     // and encoded and begun are nil
}

// finish ends the step and lets go of its file. A run can have a thousand of
// them.
func (s *runStep) finish() { s.over, s.encoded, s.begun = true, nil, nil }

type activeRun struct {
	id    string
	name  string // in the script
	steps []*runStep
	// leftOut says what the run lacks, for the page.
	leftOut string
	// refused counts the steps for which the phone did not take the settings
	// named in refusals.
	refused  int
	refusals map[string]json.RawMessage
	hot      bool // by the phone's last word
	// asked is the last step that the phone was sent. A request that comes late
	// does not take it back, so no step after it is over.
	asked int
	quiet *time.Timer
}

func (r *activeRun) step(n int) *runStep {
	if r == nil || n < 1 || n > len(r.steps) {
		return nil
	}
	return r.steps[n-1]
}

func (r *activeRun) refusedSettings() string {
	return strings.Join(slices.Sorted(maps.Keys(r.refusals)), `, `)
}

// runShow is what the page is to show: the codes of a step, the one still
// code before it, or without a stream only a note.
type runShow struct {
	number int
	step   int
	stream *jabstream.Stream
	module float64
	still  bool
	path   string
	note   string
	// job is set for codes that the page makes, id being their stream's
	// number.
	job *pageJob
	id  int64
	// finished tells the page that nothing follows, so that it lets the
	// screen of its device turn off.
	finished bool

	over     context.Context
	end      context.CancelFunc
	onScreen chan struct{} // closed when the page has shown a code
	seen     sync.Once
}

// Conductor leads test runs: a phone that is held at the page at
// /run/ joins, is told the settings of each step, and says when it has
// them. Only then do the step's codes go on screen. Between the steps one
// still code of the next step's kind gives the phone something to focus and
// expose on.
//
// All it learns goes to one log beside the decoder's records. Those carry
// the step's number, and the file they name is new in every step.
type Conductor struct {
	// Encoder, if set before Register, lets the page encode codes itself.
	Encoder *Program
	// Scanner, if set before Register, lets a phone without the app read a run
	// with the page at /run/scan.
	Scanner *Program
	// Load, if set before Register, tells how busy the device is that leads the
	// runs, in values that can be written as JSON. It must return at once.
	Load func() any

	script   func() ([]byte, error)
	diag     *Diag
	streams  *webui.JABStreams
	pictures bool // whether a frame store takes them
	limits   runLimits

	mu       sync.Mutex
	plans    []runPlan
	finished string // the name of the last run that reached its end
	run      *activeRun
	ended    map[string]string // how each earlier run ended
	display  runDisplay
	viewers  int
	lastView time.Time
	show     *runShow
	changed  chan struct{} // closed when show changes
	closed   bool
}

// NewConductor returns a Conductor of the runs of script, which it asks for
// anew before each. Its log and the records go to diag. pictures says whether
// a phone can send any.
func NewConductor(script func() ([]byte, error), diag *Diag, streams *webui.JABStreams, pictures bool) (*Conductor, error) {
	c := &Conductor{script: script, diag: diag, streams: streams, pictures: pictures, limits: defaultRunLimits, ended: make(map[string]string), changed: make(chan struct{})}
	if err := c.readScript(); err != nil {
		return nil, err
	}
	c.setShow(&runShow{note: c.invitation()})
	return c, nil
}

// readScript reads the script anew for each run, as the later ones may be
// rewritten by what the earlier ones showed. c.mu is held, or c not yet
// shared.
func (c *Conductor) readScript() error {
	data, err := c.script()
	if err != nil {
		return err
	}
	plans, err := parseRunScript(data)
	if err != nil {
		return err
	}
	c.plans = plans
	return nil
}

// nextPlan returns the place in the script of the run after the last
// finished one, the first again after the last. c.mu is held, or c not yet
// shared.
func (c *Conductor) nextPlan() int {
	last := slices.IndexFunc(c.plans, func(p runPlan) bool { return p.name == c.finished })
	return (last + 1) % len(c.plans)
}

// Register adds the addresses of the page and of a phone that joins.
func (c *Conductor) Register(mux *http.ServeMux) {
	page := func(html []byte) http.HandlerFunc {
		return func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set(`Content-Type`, `text/html; charset=utf-8`)
			w.Header().Set(`Cache-Control`, `no-store`)
			w.Write(html)
		}
	}
	mux.HandleFunc(`GET /run/{$}`, page(runPage))
	if c.Encoder != nil {
		c.Encoder.register(mux, c.pageEncodes)
	}
	if c.Scanner != nil {
		mux.HandleFunc(`GET /run/scan`, page(scanPage))
		c.Scanner.register(mux, func() bool { return true })
	}
	mux.HandleFunc(`GET /run/codes`, c.codes)
	mux.HandleFunc(`GET /run/step`, c.nextStep)
	for path, handle := range map[string]func(body json.RawMessage, browser string) (status int, answer any){
		`/run/display`: c.setDisplay,
		`/run/shown`:   c.shown,
		`/run/join`:    c.join,
		`/run/ready`:   c.ready,
		`/run/result`:  c.result,
		`/run/frames`:  c.frames,
	} {
		mux.HandleFunc(`POST `+path, func(w http.ResponseWriter, req *http.Request) {
			if !webui.SameOrigin(req) {
				http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
				return
			}
			var body json.RawMessage
			if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, maxRunBody)).Decode(&body); err != nil {
				answerRun(w, http.StatusBadRequest, runReason(`the request is no JSON object of at most 64 KiB`))
				return
			}
			status, answer := handle(body, browserName(req.UserAgent()))
			answerRun(w, status, answer)
		})
	}
}

// pageEncodes reports whether the script leaves the codes of any step to the
// page.
func (c *Conductor) pageEncodes() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.ContainsFunc(c.plans, func(p runPlan) bool {
		return slices.ContainsFunc(p.cases, func(c runCase) bool { return c.byPage })
	})
}

func runReason(format string, args ...any) any {
	return map[string]string{`reason`: fmt.Sprintf(format, args...)}
}

func answerRun(w http.ResponseWriter, status int, answer any) {
	w.Header().Set(`Content-Type`, `application/json`)
	w.Header().Set(`Cache-Control`, `no-store`)
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(answer)
}

// note appends an event to the run's log.
func (c *Conductor) note(event string, fields map[string]any) {
	fields[`t`], fields[`event`] = time.Now().UnixMilli(), event
	line, err := json.Marshal(fields)
	if err == nil {
		err = c.diag.appendFile(c.diag.runPath, append(line, '\n'))
	}
	if err != nil {
		c.diag.logger.Printf(`run log: %v`, err)
	}
}

// invitation names the next run and its place, so that whoever holds the
// phone knows how many are left and when to stop. Like the app it calls them
// parts, as "next run" sounds like all of them once more. c.mu is held, or c
// not yet shared.
func (c *Conductor) invitation() string {
	next := c.nextPlan()
	if c.allDone() {
		return fmt.Sprintf(`All parts are done, %d of %d. Another start repeats them from %s.`, len(c.plans), len(c.plans), c.plans[0].name)
	}
	return fmt.Sprintf(`Next part, %d of %d: %s`, next+1, len(c.plans), c.plans[next].name)
}

// allDone reports whether the last run of the script reached its end. c.mu is
// held, or c not yet shared.
func (c *Conductor) allDone() bool { return c.finished == c.plans[len(c.plans)-1].name }

// setShow changes what the page shows. c.mu is held, or c not yet shared.
func (c *Conductor) setShow(show *runShow) {
	if c.show != nil {
		c.show.end()
		show.number = c.show.number + 1
	} else {
		show.number = 1
	}
	show.over, show.end = context.WithCancel(context.Background())
	show.onScreen = make(chan struct{})
	if show.stream != nil {
		c.diag.showsInRun(show.stream.FileID())
	}
	c.show = show
	close(c.changed)
	c.changed = make(chan struct{})
}

// prepare shows the still code before a step and encodes the step's file
// meanwhile, or ends with a note after the last step. c.mu is held.
func (c *Conductor) prepare(n int) {
	step := c.run.step(n)
	if step == nil {
		c.setShow(&runShow{note: `The last step is over.`})
		return
	}
	seed, size := newSeed(), c.limits.bytes>>6
	still, err := step.stream(seed, size)
	if err != nil {
		c.endRun(fmt.Sprintf(`step %d cannot be encoded: %v`, n, err))
		return
	}
	show := &runShow{step: n, stream: still, module: step.module, still: true}
	if step.byPage {
		show.job = newPageJob(still, seed, size)
		show.job.Still = true
		show.job.Then = newPageJob(still, step.seed, step.size)
	}
	c.setShow(show)
	go step.encoded()
}

// endRun closes the active run. One that reached its end is not offered
// again before the others. c.mu is held.
func (c *Conductor) endRun(how string) {
	if c.run == nil {
		return
	}
	c.run.quiet.Stop()
	c.ended[c.run.id] = how
	if how == runDone {
		c.finished = c.run.name
	}
	c.note(`end`, map[string]any{`run`: c.run.id, `end`: how})
	c.diag.logger.Printf(`run %s end: %s`, c.run.id, oneLine(how))
	note := fmt.Sprintf(`%s: %s. %s`, c.run.id, how, c.run.leftOut)
	if how == runDone && c.run.refused > 0 {
		note += fmt.Sprintf(`The phone refused %d of %d steps: %s. `, c.run.refused, len(c.run.steps), c.run.refusedSettings())
	}
	if c.run.hot {
		note += `The phone is hot: let it cool down before the next part. `
	}
	c.setShow(&runShow{note: note + c.invitation(), finished: how == runDone && c.allDone()})
	c.run = nil
}

const runDone = `done`

// oneLine keeps a text with words of the phone from ending the line of the log
// that it is in.
func oneLine(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
}

// alive puts off the end of a silent run. c.mu is held.
func (c *Conductor) alive(more float64) {
	c.run.quiet.Reset(c.limits.silence + time.Duration(more*float64(time.Second)))
}

// displayOpen reports whether a page is there to show codes. c.mu is held.
func (c *Conductor) displayOpen() bool {
	return c.display.Page != `` && (c.viewers > 0 || time.Since(c.lastView) < c.limits.displayGone)
}

// Close ends the run under way and lets no other begin. The phone still
// learns so when it asks for its next step.
func (c *Conductor) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.endRun(`the runs were closed on the display`)
	c.setShow(&runShow{note: `The runs are closed.`})
}

// awaitEncoder waits while the page loads the encoder that the next run needs.
// Without it a join soon after the page was opened, or after the script changed,
// would lose these steps. c.mu is held, but not while it waits.
func (c *Conductor) awaitEncoder() {
	byPage := func(c runCase) bool { return c.byPage }
	if c.Encoder == nil || !slices.ContainsFunc(c.plans[c.nextPlan()].cases, byPage) {
		return
	}
	loading := func() bool { return !c.closed && !c.display.Encoder && c.display.EncoderError == `` }
	if loading() {
		// the page looks for the encoder whenever it gets an answer
		c.setShow(&runShow{note: c.invitation()})
	}
	for end := time.Now().Add(c.limits.encoderWait); loading() && time.Now().Before(end); {
		c.mu.Unlock()
		time.Sleep(50 * time.Millisecond)
		c.mu.Lock()
	}
	// another phone may have joined meanwhile
	c.endRun(`a phone joined anew`)
}

func (c *Conductor) join(body json.RawMessage, browser string) (int, any) {
	var phone runPhone
	if err := json.Unmarshal(body, &phone); err != nil {
		return http.StatusBadRequest, runReason(`join: %v`, err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return http.StatusConflict, runReason(`The runs were closed on the display.`)
	}
	if !c.displayOpen() {
		return http.StatusConflict, runReason(`Open serve's page %s on the display first.`, RunPath)
	}
	c.endRun(`a phone joined anew`)
	if err := c.readScript(); err != nil {
		c.diag.logger.Printf(`run script: %v`, err)
		return http.StatusConflict, runReason(`serve cannot read the script: %v`, err)
	}
	if c.awaitEncoder(); c.closed {
		return http.StatusConflict, runReason(`The runs were closed on the display.`)
	}
	next := c.nextPlan()
	plan := c.plans[next]
	id := plan.name + `-` + time.Now().Format(`150405.000`)
	seed := rand.Uint64()
	reasons := make([]string, len(plan.cases))
	skipped := []map[string]any{}
	for i := range plan.cases {
		plan.cases[i] = plan.cases[i].offeredBy(phone)
		if reasons[i] = plan.cases[i].missing(phone, c.display, c.pictures); reasons[i] != `` {
			skipped = append(skipped, map[string]any{`sender`: plan.cases[i].Shown, `phone`: plan.cases[i].Phone, `reason`: reasons[i]})
		}
	}
	run := &activeRun{id: id, name: plan.name, refusals: make(map[string]json.RawMessage)}
	seconds, frames := 0., 0
	for _, i := range plan.order(seed) {
		if reasons[i] != `` {
			continue
		}
		step := &runStep{runCase: plan.cases[i], Step: len(run.steps) + 1, seed: newSeed()}
		step.size = c.limits.bytes * int(math.Ceil(step.Seconds/c.limits.fileSeconds))
		step.marked = phone.MarkedTests
		step.encoded = sync.OnceValues(func() (*jabstream.Stream, error) { return step.stream(step.seed, step.size) })
		run.steps = append(run.steps, step)
		seconds += step.Seconds + 2 // the phone takes some time to change its settings
		frames += step.Frames
	}
	c.note(`join`, map[string]any{`run`: id, `seed`: strconv.FormatUint(seed, 10), `steps`: run.steps, `skipped`: skipped, `phone`: c.diag.keep(joinFields, `join`, body), `browser`: browser, `display`: c.display})
	refuse := func(reason string) (int, any) {
		// whoever follows the log waits for the end of each join
		c.ended[id] = reason
		c.note(`end`, map[string]any{`run`: id, `end`: reason})
		return http.StatusConflict, runReason(`%s`, reason)
	}
	if len(run.steps) == 0 {
		return refuse(fmt.Sprintf(`No step of %s is possible: %s.`, plan.name, reasons[0]))
	}
	if offer := phone.Captures[`frames`]; offer.Max != nil && float64(frames) > *offer.Max {
		return refuse(fmt.Sprintf(`%s asks for %d pictures, and the phone offers at most %g in a run.`, plan.name, frames, *offer.Max))
	}
	c.diag.logger.Printf(`run %s start steps=%d skipped=%d`, id, len(run.steps), len(skipped))
	run.quiet = time.AfterFunc(c.limits.silence, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.run == run {
			c.endRun(`the phone fell silent`)
		}
	})
	if len(skipped) > 0 {
		run.leftOut = fmt.Sprintf(`%d of %d settings were left out: %s. `, len(skipped), len(plan.cases), skipped[0][`reason`])
	}
	c.run = run
	c.prepare(1)
	// number and of let the phone offer the next run only where there is one:
	// a join after the last run would start the script again. awake lets it
	// warn that the screen of the display may turn off during the run.
	return http.StatusOK, map[string]any{`awake`: c.display.Awake, `run`: id, `number`: next + 1, `of`: len(c.plans), `steps`: len(run.steps), `seconds`: math.Ceil(seconds), `frames`: frames, `skipped`: skipped}
}

func (c *Conductor) nextStep(w http.ResponseWriter, req *http.Request) {
	query := req.URL.Query()
	after, err := strconv.Atoi(query.Get(`after`))
	if err != nil || after < 0 {
		answerRun(w, http.StatusBadRequest, runReason(`after must be the number of a step, or 0`))
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	id := query.Get(`run`)
	if c.run != nil && c.run.id == id {
		if after >= len(c.run.steps) {
			how := runDone
			if c.run.refused == len(c.run.steps) {
				// nothing was measured, so the run is offered again
				how = `the phone refused every step: ` + c.run.refusedSettings()
			}
			c.endRun(how)
		} else if !c.displayOpen() {
			c.endRun(`the display's page is gone`)
		}
	}
	if c.run == nil || c.run.id != id {
		how := c.ended[id]
		if how == `` {
			how = `serve does not know this run`
		}
		answerRun(w, http.StatusOK, map[string]string{`end`: how})
		return
	}
	step := c.run.step(after + 1)
	c.alive(0)
	if step.Step > c.run.asked {
		c.run.asked = step.Step
		if c.show.step != step.Step {
			c.prepare(step.Step)
		}
	}
	answer := map[string]any{`step`: step.Step, `seconds`: step.Seconds, `phone`: step.Phone}
	if step.Frames > 0 {
		answer[`capture`] = map[string]int{`frames`: step.Frames}
	}
	answerRun(w, http.StatusOK, answer)
}

// runReport is what serve reads of a phone's word on a step.
type runReport struct {
	Run     string                     `json:"run"`
	Step    int                        `json:"step"`
	Refused map[string]json.RawMessage `json:"refused"`
	Heat    string                     `json:"heat"` // the phone's thermal state, as iOS names it
}

// report returns the step a phone reports on. c.mu is held.
func (c *Conductor) report(body json.RawMessage) (runReport, *runStep, any) {
	var report runReport
	if err := json.Unmarshal(body, &report); err != nil {
		return report, nil, runReason(`%v`, err)
	}
	if c.run == nil || c.run.id != report.Run {
		return report, nil, runReason(`the run is over`)
	}
	step := c.run.step(report.Step)
	if step == nil || step.Step != c.run.asked && !step.over {
		return report, nil, runReason(`the run is at step %d`, c.run.asked)
	}
	return report, step, nil
}

// stepSkipped tells a phone that a step shows no codes. Any other answer to
// ready means that they are on screen, also if the phone refused an optional
// setting.
var stepSkipped = map[string]bool{`skipped`: true}

// ready starts the codes of a step whose settings the phone has, and
// answers once they are on screen. The phone sends it again when the answer
// was lost.
func (c *Conductor) ready(body json.RawMessage, _ string) (int, any) {
	c.mu.Lock()
	report, step, reason := c.report(body)
	if reason != nil {
		c.mu.Unlock()
		return http.StatusConflict, reason
	}
	run := c.run
	c.alive(step.Seconds)
	if step.over {
		c.mu.Unlock()
		return http.StatusOK, stepSkipped
	}
	if step.begun == nil {
		c.note(`ready`, map[string]any{`run`: run.id, `step`: step.Step, `phone`: c.diag.keep(readyFields, `ready`, body)})
		run.hot = report.Heat == `serious` || report.Heat == `critical`
		if len(report.Refused) > 0 {
			c.diag.logger.Printf(`run %s step=%d refused by the phone: %s`, run.id, step.Step, oneLine(fmt.Sprint(slices.Sorted(maps.Keys(report.Refused)))))
		}
		maps.DeleteFunc(report.Refused, func(name string, _ json.RawMessage) bool { return slices.Contains(step.Optional, name) })
		if len(report.Refused) > 0 {
			step.finish()
			run.refused++
			maps.Copy(run.refusals, report.Refused)
			c.prepare(step.Step + 1)
			c.mu.Unlock()
			return http.StatusOK, stepSkipped
		}
		st, err := step.encoded()
		if err != nil {
			c.endRun(fmt.Sprintf(`step %d cannot be encoded: %v`, step.Step, err))
			c.mu.Unlock()
			return http.StatusConflict, runReason(`%v`, err)
		}
		step.begun = &runShow{step: step.Step, stream: st, module: step.module, path: fmt.Sprintf(`%s%s/%d`, RunPath, run.id, step.Step)}
		if step.byPage {
			step.begun.job = newPageJob(st, step.seed, step.size)
			step.begun.job.FileID = fmt.Sprintf(`%08x`, st.FileID())
			step.begun.id = c.streams.Number()
		}
		step.cpu, step.load = readCPUTimes(), c.readLoad()
		c.setShow(step.begun)
		if show := step.begun; step.byPage {
			go c.streams.Follow(show.over, show.id, show.path, st)
		}
	}
	show := step.begun
	c.mu.Unlock()

	shown := true
	select {
	case <-show.onScreen:
	case <-show.over.Done():
	case <-time.After(c.limits.showWait):
		shown = false
		c.diag.logger.Printf(`run %s step=%d: the page has shown no code`, run.id, step.Step)
	}
	c.note(`begin`, map[string]any{`run`: run.id, `step`: step.Step, `file_id`: fmt.Sprintf(`%08x`, show.stream.FileID()), `on_screen`: shown})
	return http.StatusOK, struct{}{}
}

// readLoad returns what Load says, or nil without one. A value that JSON does
// not have must not cost the log the event that it is in.
func (c *Conductor) readLoad() any {
	if c.Load == nil {
		return nil
	}
	load, err := json.Marshal(c.Load())
	if err != nil {
		return err.Error()
	}
	return json.RawMessage(load)
}

func (c *Conductor) result(body json.RawMessage, _ string) (int, any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, step, reason := c.report(body)
	if reason != nil {
		return http.StatusConflict, reason
	}
	c.alive(0)
	if !step.over {
		fields := map[string]any{`run`: c.run.id, `step`: step.Step, `phone`: c.diag.keep(resultFields, `result`, body)}
		if step.begun != nil {
			readCPUTimes().noteSince(step.cpu, fields)
			if step.load != nil {
				fields[`provider`] = []any{step.load, c.readLoad()}
			}
		}
		c.note(`result`, fields)
		step.finish()
		c.prepare(step.Step + 1)
	}
	return http.StatusOK, struct{}{}
}

// frames takes the count of the pictures, which arrive after the run.
func (c *Conductor) frames(body json.RawMessage, _ string) (int, any) {
	c.note(`frames`, map[string]any{`phone`: c.diag.keep(framesFields, `frames`, body)})
	return http.StatusOK, struct{}{}
}

// setDisplay takes the state of a page. The page opened last shows the
// codes.
func (c *Conductor) setDisplay(body json.RawMessage, browser string) (int, any) {
	var display runDisplay
	if err := json.Unmarshal(body, &display); err != nil || display.Page == `` {
		return http.StatusBadRequest, runReason(`the state of the display cannot be read`)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if display.Page != c.display.Page {
		c.lastView = time.Now()
	}
	display.Browser = browser
	c.display = display
	c.note(`display`, map[string]any{`display`: display})
	return http.StatusOK, struct{}{}
}

// shown takes the times at which codes went on screen: pairs of a code's
// place in its stream and the page's clock in Unix milliseconds. For codes that
// the page made, encode_ms has the time that each took, and no_gpu why the
// processor made the last ones, if it did.
func (c *Conductor) shown(body json.RawMessage, _ string) (int, any) {
	var report struct {
		Show   int          `json:"show"`
		Stream int64        `json:"stream"`
		Codes  [][2]float64 `json:"codes"`
		Encode []float64    `json:"encode_ms"`
		NoGPU  string       `json:"no_gpu"`
	}
	if err := json.Unmarshal(body, &report); err != nil || len(report.Codes) == 0 {
		return http.StatusBadRequest, runReason(`the times cannot be read`)
	}
	c.mu.Lock()
	show := c.show
	c.mu.Unlock()
	if show.number == report.Show {
		show.seen.Do(func() { close(show.onScreen) })
	}
	if report.Stream != 0 {
		fields := map[string]any{`stream`: report.Stream, `codes`: report.Codes}
		if len(report.Encode) > 0 {
			fields[`encode_ms`], fields[`no_gpu`] = report.Encode, report.NoGPU
		}
		c.note(`shown`, fields)
	}
	return http.StatusOK, struct{}{}
}

// codes answers the page with what to show after the show it names: a
// stream as from /jab/, which ends with the show, a job for codes that the page
// makes until the next answer, or no content for none. The show's number and
// its note are in headers.
func (c *Conductor) codes(w http.ResponseWriter, req *http.Request) {
	after, _ := strconv.Atoi(req.URL.Query().Get(`after`))
	page := req.URL.Query().Get(`page`)
	c.mu.Lock()
	c.viewers++
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.viewers--
		c.lastView = time.Now()
		c.mu.Unlock()
	}()
	poll := time.NewTimer(runPoll)
	defer poll.Stop()
	var show *runShow
	for {
		c.mu.Lock()
		current, changed, mine, closed := c.show, c.changed, page == c.display.Page, c.closed
		c.mu.Unlock()
		if !mine {
			http.Error(w, `another page shows the codes`, http.StatusConflict)
			return
		}
		if current.number != after {
			show = current
			break
		}
		if closed {
			http.Error(w, `the runs are closed`, http.StatusServiceUnavailable)
			return
		}
		select {
		case <-changed:
		case <-poll.C:
			w.WriteHeader(http.StatusNoContent)
			return
		case <-req.Context().Done():
			return
		}
	}
	header := w.Header()
	header.Set(`Cache-Control`, `no-store`)
	header.Set(`Run-Show`, strconv.Itoa(show.number))
	header.Set(`Run-Note`, url.PathEscape(show.note))
	if show.finished {
		header.Set(`Run-Finished`, `1`)
	}
	if show.stream == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	header.Set(`Run-Module`, strconv.FormatFloat(show.module, 'g', -1, 64))
	if show.job != nil {
		header.Set(`Run-Stream`, strconv.FormatInt(show.id, 10))
		header.Set(`Content-Type`, `application/json`)
		json.NewEncoder(w).Encode(show.job)
		return
	}
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	defer context.AfterFunc(show.over, cancel)()
	if show.still {
		code, err := firstCode(show.stream)
		if err != nil || modulestream.NewWriter(w, true).Write(code) != nil {
			return
		}
		<-ctx.Done()
		return
	}
	id := c.streams.Number()
	header.Set(`Run-Stream`, strconv.FormatInt(id, 10))
	c.streams.Send(w, req.WithContext(ctx), id, show.path, show.stream, false)
}

func firstCode(st *jabstream.Stream) (*image.Paletted, error) {
	for sealed := range st.FrameBytes() {
		return st.Modules(sealed)
	}
	return nil, io.ErrUnexpectedEOF
}
