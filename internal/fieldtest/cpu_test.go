package fieldtest

import (
	"maps"
	"testing"
)

func TestCPUTimes(t *testing.T) {
	const (
		stat     = "cpu  100 20 30 800 40 5 5 0 60 10\ncpu0 1 2 3 4 5 6 7 8 9 10\n"
		later    = "cpu  150 20 50 820 50 5 5 0 90 10\ncpu0 1 2 3 4 5 6 7 8 9 10\n"
		pressure = "some avg10=0.85 avg60=1.15 avg300=8.15 total=5000\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n"
		longer   = "some avg10=0.85 avg60=1.15 avg300=8.15 total=47000\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n"
	)
	for name, tt := range map[string]struct {
		then, now cpuTimes
		want      map[string]any
	}{
		`both`:         {parseCPUTimes(stat, pressure), parseCPUTimes(later, longer), map[string]any{`cpu_wait_ms`: uint64(42), `cpu_busy`: .7}},
		`no pressure`:  {parseCPUTimes(stat, ``), parseCPUTimes(later, ``), map[string]any{`cpu_busy`: .7}},
		`other system`: {parseCPUTimes(``, ``), parseCPUTimes(``, ``), map[string]any{}},
		`own time`:     {cpuTimes{own: 5000}, cpuTimes{own: 47900}, map[string]any{`process_cpu_ms`: uint64(42)}},
		`unreadable`:   {parseCPUTimes(`cpu 1 2`, `some`), parseCPUTimes(`cpu a b c d e f g h`, `some total=x`), map[string]any{}},
		`backwards`:    {parseCPUTimes(later, longer), parseCPUTimes(stat, pressure), map[string]any{}},
	} {
		got := map[string]any{}
		tt.now.noteSince(tt.then, got)
		if !maps.Equal(got, tt.want) {
			t.Errorf("%s: %v, want %v", name, got, tt.want)
		}
	}
}
