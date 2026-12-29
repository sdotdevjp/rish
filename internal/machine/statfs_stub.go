//go:build !linux && !android && !darwin && !ios

package machine

import (
	"os"
	"syscall"
)

// hostStatfsPath is statfs.go's helper for the remaining hosts
// (the Web build): there is no host filesystem to ask, so the
// call is refused with ENOSYS rather than answered with invented
// numbers, as the socket syscalls are there.
func hostStatfsPath(path string) (statfsData, error) {
	return statfsData{}, syscall.ENOSYS
}

// hostStatfsFd is hostStatfsPath for an open host file.
func hostStatfsFd(f *os.File) (statfsData, error) {
	return statfsData{}, syscall.ENOSYS
}
