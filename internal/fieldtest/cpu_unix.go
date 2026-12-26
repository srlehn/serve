//go:build unix

package fieldtest

import "syscall"

// ownCPUTime returns the microseconds of processor time that this program has
// used, which a phone tells an app where it hides how busy it is as a whole.
func ownCPUTime() uint64 {
	var used syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &used) != nil {
		return 0
	}
	return uint64(used.Utime.Nano()+used.Stime.Nano()) / 1000
}
