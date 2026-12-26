package fieldtest

import (
	"math"
	"os"
	"strconv"
	"strings"
)

// cpuTimes are counters that say how busy the computer is, which only Linux
// has, and how busy this program. Their growth over a step tells whether
// something else ran beside it, which a load average, as a mean over a longer
// time, would blur.
type cpuTimes struct {
	waited      uint64 // microseconds in which some program had no processor
	busy, total uint64 // of all processors, in clock ticks
	own         uint64 // microseconds that this program used, on all processors
}

// readCPUTimes leaves the counters at 0 that the system does not have.
func readCPUTimes() cpuTimes {
	stat, _ := os.ReadFile(`/proc/stat`)
	pressure, _ := os.ReadFile(`/proc/pressure/cpu`)
	t := parseCPUTimes(string(stat), string(pressure))
	t.own = ownCPUTime()
	return t
}

func parseCPUTimes(stat, pressure string) (t cpuTimes) {
	line, _, _ := strings.Cut(stat, "\n")
	// user, nice, system, idle, iowait, irq, softirq and steal; the guest
	// columns after them are part of the first two.
	if columns := strings.Fields(line); len(columns) >= 9 && columns[0] == `cpu` {
		for i, column := range columns[1:9] {
			n, _ := strconv.ParseUint(column, 10, 64)
			t.total += n
			if i != 3 && i != 4 {
				t.busy += n
			}
		}
	}
	line, _, _ = strings.Cut(pressure, "\n")
	if _, total, ok := strings.Cut(line, ` total=`); ok && strings.HasPrefix(line, `some `) {
		t.waited, _ = strconv.ParseUint(total, 10, 64)
	}
	return t
}

// noteSince adds what the counters grew by since then to the fields of an
// event, and nothing for a counter that the system does not have.
func (t cpuTimes) noteSince(then cpuTimes, fields map[string]any) {
	if then.waited > 0 && t.waited >= then.waited {
		fields[`cpu_wait_ms`] = (t.waited - then.waited) / 1000
	}
	if then.own > 0 && t.own >= then.own {
		fields[`process_cpu_ms`] = (t.own - then.own) / 1000
	}
	// iowait may shrink, and the sum with it
	if then.total > 0 && t.total > then.total && t.busy >= then.busy {
		fields[`cpu_busy`] = math.Round(1000*float64(t.busy-then.busy)/float64(t.total-then.total)) / 1000
	}
}
