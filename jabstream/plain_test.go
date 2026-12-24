package jabstream

import (
	"errors"
	"image"
	"strings"
	"testing"

	"github.com/srlehn/jabcode"
	"github.com/srlehn/jabcode/jabenc"
)

// A reader that knows nothing of serve gets the text itself.
func TestPlainReadsAsAnOrdinaryCode(t *testing.T) {
	long := strings.Repeat(`0123456789`, 60)
	for _, tt := range []struct {
		name, text string
		plan       Plan
	}{
		{`short`, `x`, Plan{}},
		{`link`, `https://example.org/a?b=c&d=%20`, Plan{Area: image.Pt(230, 120)}},
		{`not ASCII`, "Gr\u00fc\u00dfe \u65e5\u672c\u8a9e \U0001f44b\r\n\ttab", Plan{Area: image.Pt(45, 100)}},
		{`escapes and zero bytes`, "\\000026 \\\\ \x00\x1d end\x00", Plan{}},
		{`magic later on`, ` qS`, Plan{}},
		{`one byte of the magic`, `q`, Plan{}},
		{`long`, long, Plan{Version: 20}},
		{`4 colors`, long, Plan{Version: 20, Colors: 4}},
		{`more colors than every reader knows`, long, Plan{Version: 20, Colors: 64}},
		{`weak level`, long, Plan{Version: 20, ECC: 4}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			img, err := Plain(tt.text, &Options{Plan: tt.plan, ModulePx: 6})
			if err != nil {
				t.Fatal(err)
			}
			msg, err := jabcode.DecodeMessage(img)
			if err != nil {
				t.Fatal(err)
			}
			if got := string(msg.Data); got != tt.text {
				t.Errorf("read %q, want %q", got, tt.text)
			}
			if len(msg.Controls) != 0 {
				t.Errorf("the code has the controls %v", msg.Controls)
			}
		})
	}
}

// Of the settings only the colors and the weak levels of error
// correction give way, and the symbol is the smallest that holds the
// text.
func TestPlainSymbol(t *testing.T) {
	text := strings.Repeat(`0123456789`, 60)
	for _, tt := range []struct {
		plan        Plan
		colors, ecc int
	}{
		{Plan{}, 8, 3},
		{Plan{Colors: 4}, 4, 3},
		{Plan{Colors: 256}, 8, 3},
		{Plan{ECC: 1}, 8, 3},
		{Plan{ECC: 2}, 8, 3},
		{Plan{ECC: 3}, 8, 3},
		{Plan{ECC: 4}, 8, 5},
		{Plan{ECC: 6}, 8, 6},
	} {
		img, err := Plain(text, &Options{Plan: tt.plan, ModulePx: 1})
		if err != nil {
			t.Fatalf("%+v: %v", tt.plan, err)
		}
		capacity := func(version int) int {
			plan, err := jabenc.NewOpaquePlan(image.Pt(version, version), jabenc.WithColors(tt.colors), jabenc.WithECCLevel(tt.ecc))
			if err != nil {
				t.Fatal(err)
			}
			return plan.Capacity()
		}
		version := minVersion
		for capacity(version) < len(text) {
			version++
		}
		if want := side(version) + 4; img.Rect.Dx() != want || img.Rect.Dy() != want {
			t.Errorf("%+v: %v modules with the quiet zone, want %d a side", tt.plan, img.Rect.Size(), want)
		}
	}
}

// What cannot go as an ordinary code is refused, not sent in another form.
func TestPlainRefuses(t *testing.T) {
	small := Plan{Version: 8}
	room := Capacity(small) + 4
	if _, err := Plain(strings.Repeat(`x`, room), &Options{Plan: small}); err != nil {
		t.Errorf("a text of the full %d bytes: %v", room, err)
	}
	for name, text := range map[string]string{
		`one byte too long`:      strings.Repeat(`x`, room+1),
		`starts like a frame`:    `qSecret`,
		`is the magic of frames`: `qS`,
	} {
		if _, err := Plain(text, &Options{Plan: small}); !errors.Is(err, ErrNotPlain) {
			t.Errorf("%s: %v, want ErrNotPlain", name, err)
		}
	}
	for name, plan := range map[string]Plan{
		`no such version`: {Version: 33},
		`no such level`:   {ECC: 11},
		`no such colors`:  {Colors: 5},
		`too small`:       {Area: image.Pt(15, 15)},
	} {
		if _, err := Plain(`x`, &Options{Plan: plan}); err == nil || errors.Is(err, ErrNotPlain) {
			t.Errorf("%s: %v, want an error of the plan", name, err)
		}
	}
	if _, err := Plain(``, nil); err == nil {
		t.Error("an empty text gives a code")
	}
}
