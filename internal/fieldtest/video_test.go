package fieldtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/srlehn/serve/jabstream/receive"
)

func videoScript(sets string) []byte {
	return []byte(`{"seconds": 0.4, "sender": {"colors": 8, "ecc": 1}, "runs": [{"name": "tv", "sets": [` + sets + `]}]}`)
}

// Nobody films codes that the compression spoiled, and the joined file has all
// those that were read before it was joined.
func TestWriteVideo(t *testing.T) {
	if _, err := exec.LookPath(`ffmpeg`); err != nil {
		t.Skip(`no ffmpeg`)
	}
	for _, codec := range []string{`h264`, `h265`} {
		t.Run(codec, func(t *testing.T) {
			t.Parallel()
			testWriteVideo(t, codec)
		})
	}
}

func testWriteVideo(t *testing.T, codec string) {
	target := filepath.Join(t.TempDir(), `tv.mp4`)
	var said []string
	script := videoScript(`
		{"sender.module": 8, "sender.area": "57x37", "sender.fps": 15},
		{"sender.module": 2, "sender.area": "285x205", "sender.fps": 30}`)
	options := VideoOptions{Size: image.Pt(640, 480), Codec: codec, Limit: 6}
	err := WriteVideo(t.Context(), script, target, options, func(format string, args ...any) {
		said = append(said, fmt.Sprintf(format, args...))
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(said) != 3 || !strings.HasPrefix(said[0], `left out`) || !strings.Contains(said[0], `module:2`) ||
		!strings.HasPrefix(said[1], `step 1 at 12.0 s`) || !strings.Contains(said[1], `module:8`) || said[2] != `ends at 17.4 s` {
		t.Errorf("said %q", said)
	}
	out, err := exec.Command(`ffprobe`, `-v`, `error`, `-count_packets`, `-show_entries`, `stream=nb_read_packets,pix_fmt`, `-of`, `csv=p=0`, target).Output()
	if got := strings.TrimSpace(string(out)); err != nil || got != `yuv420p,522` {
		t.Errorf("the file has %q, %v", got, err)
	}
	list, steps, err := videoSteps(script, options)
	if err != nil {
		t.Fatal(err)
	}
	codes, err := steps[0].shots(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	infos, err := infoShots(list, steps[:1], options)
	if err != nil {
		t.Fatal(err)
	}
	if whole, err := readVideo(t.Context(), slices.Concat(infos[0], codes, infos[1]), target, options.Size); err != nil || !whole {
		t.Errorf("all codes of the joined file can be read: %t, %v", whole, err)
	}
	if entries, err := os.ReadDir(filepath.Dir(target)); err != nil || len(entries) != 1 {
		t.Errorf("left behind: %v, %v", entries, err)
	}
}

func TestVideoSteps(t *testing.T) {
	options := VideoOptions{Size: image.Pt(640, 480)}
	good := `{"sender.module": 8, "sender.area": "57x37", "sender.fps": 15}`
	_, steps, err := videoSteps(videoScript(good+`,`+good), options)
	if err != nil {
		t.Fatal(err)
	}
	if steps[0].codes != 6 || steps[0].each != 2 || steps[0].fileID == steps[1].fileID {
		t.Errorf("%d codes of %d pictures, files %x and %x", steps[0].codes, steps[0].each, steps[0].fileID, steps[1].fileID)
	}
	// a phone knows a step by its file, whichever copy of the video it films
	_, again, err := videoSteps(videoScript(good), options)
	if err != nil || again[0].fileID != steps[0].fileID {
		t.Errorf("the same step has another file, %v", err)
	}
	// the time told to a phone is that of whole codes
	for seconds, want := range map[string]float64{`0.1`: 2. / 15, `0.5`: 8. / 15, `2.3`: 35. / 15} {
		script := bytes.Replace(videoScript(good), []byte(`0.4`), []byte(seconds), 1)
		_, steps, err := videoSteps(script, options)
		if err != nil {
			t.Fatal(err)
		}
		infos, err := infoShots(`tv`, steps, options)
		if err != nil {
			t.Fatal(err)
		}
		phone := receive.NewCollector(receive.Limits{Tests: true})
		progress, err := phone.AddBytes(infos[0][0].sealed)
		if err != nil {
			t.Fatal(err)
		}
		_, content, err := phone.FileByID(progress.FileID)
		if err != nil {
			t.Fatal(err)
		}
		var told videoInfo
		if err := json.Unmarshal(content, &told); err != nil {
			t.Fatal(err)
		}
		if shown := float64(steps[0].codes*steps[0].each) / videoRate; shown != want || told.Seconds != want {
			t.Errorf("%s s: %g s are told and %g shown, want %g", seconds, told.Seconds, shown, want)
		}
	}
	for name, set := range map[string]string{
		`odd module`:      `{"sender.module": 5, "sender.area": "57x37", "sender.fps": 15}`,
		`fraction`:        `{"sender.module": 5.5, "sender.area": "57x37", "sender.fps": 15}`,
		`uneven rate`:     `{"sender.module": 8, "sender.area": "57x37", "sender.fps": 20}`,
		`too large`:       `{"sender.module": 8, "sender.area": "77x57", "sender.fps": 15}`,
		`the phone's own`: `{"sender.module": 8, "sender.area": "57x37", "sender.fps": 15, "phone.route": "auto"}`,
	} {
		if _, _, err := videoSteps(videoScript(set), options); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}
