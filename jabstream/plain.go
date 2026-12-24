package jabstream

import (
	"errors"
	"fmt"
	"image"

	"github.com/srlehn/serve/jabstream/receive"
)

// ErrNotPlain is returned for a text that cannot be sent as a plain code
// and has to go as a file through Encode.
var ErrNotPlain = errors.New(`jabstream: the text does not fit a plain code`)

// Plain draws text as one ordinary JAB Code, which any reader shows
// without knowing the frames of a stream. It takes the smallest symbol
// that holds the text, within the size of options.Plan and in about its
// proportions, so that its modules can be larger on the same screen.
//
// Two settings of the plan give way, because nothing but the code itself
// protects the text: more than 8 colors become 8, which is the most that
// every reader knows, and the levels of error correction at which some
// symbol sizes cannot tell two of their bits apart become the next
// higher one.
//
// The error is ErrNotPlain for a text that is longer than the plan's
// size holds, and for one that a receiver would take for a frame. It is
// never sent in another form instead, so that the caller decides.
func Plain(text string, options *Options) (*image.Paletted, error) {
	var configured Options
	if options != nil {
		configured = *options
	}
	configured.Plan.Colors = min(configured.Plan.Colors, 8)
	opt, err := configured.withDefaults()
	if err != nil {
		return nil, err
	}
	switch opt.Plan.ECC {
	case 1, 2:
		opt.Plan.ECC = 3
	case 4:
		opt.Plan.ECC = 5
	}
	if _, err := opt.Plan.opaquePlan(); err != nil {
		return nil, err
	}
	content := []byte(text)
	if receive.Framed(content) {
		return nil, fmt.Errorf(`%w: it starts like a frame`, ErrNotPlain)
	}
	opt.Plan = opt.Plan.smallest(func(p Plan) bool {
		plan, err := p.opaquePlan()
		return err == nil && plan.Capacity() >= len(content)
	})
	plan, err := opt.Plan.opaquePlan()
	if err != nil {
		return nil, err
	}
	if len(content) > plan.Capacity() {
		return nil, fmt.Errorf(`%w: %d bytes of at most %d`, ErrNotPlain, len(content), plan.Capacity())
	}
	return (&Stream{plan: plan, opt: opt}).Render(content)
}
