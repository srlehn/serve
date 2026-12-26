package fieldtest

import (
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func videoScript(sets string) []byte {
	return []byte(`{"seconds": 0.4, "sender": {"colors": 8, "ecc": 1}, "runs": [{"name": "tv", "sets": [` + sets + `]}]}`)
}

// The finished file is read again, so that nobody films codes that the
// compression spoiled.
func TestWriteVideo(t *testing.T) {
	if _, err := exec.LookPath(`ffmpeg`); err != nil {
		t.Skip(`no ffmpeg`)
	}
	target := filepath.Join(t.TempDir(), `tv.mp4`)
	var said []string
	script := videoScript(`
		{"sender.module": 8, "sender.area": "57x37", "sender.fps": 15},
		{"sender.module": 2, "sender.area": "285x205", "sender.fps": 30}`)
	err := WriteVideo(t.Context(), script, target, VideoOptions{Size: image.Pt(640, 480), Codec: `h264`, Limit: 6}, func(format string, args ...any) {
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
	if steps[0].codes != 6 || steps[0].each != 2 || steps[0].stream.FileID() == steps[1].stream.FileID() {
		t.Errorf("%d codes of %d pictures, files %x and %x", steps[0].codes, steps[0].each, steps[0].stream.FileID(), steps[1].stream.FileID())
	}
	// a phone knows a step by its file, whichever copy of the video it films
	_, again, err := videoSteps(videoScript(good), options)
	if err != nil || again[0].stream.FileID() != steps[0].stream.FileID() {
		t.Errorf("the same step has another file, %v", err)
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
