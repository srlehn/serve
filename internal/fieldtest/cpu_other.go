//go:build !unix

package fieldtest

func ownCPUTime() uint64 { return 0 }
