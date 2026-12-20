//go:build linux || android

package machine

import (
	"syscall"
	"time"
	"unsafe"
)

// lutimens sets a symlink's own times through the host utimensat
// with AT_SYMLINK_NOFOLLOW, the one form os.Chtimes cannot express.
// The host's utimensat takes the same argument layout on Linux and
// Darwin even though the syscall numbers differ.
func lutimens(path string, atime, mtime time.Time) uint64 {
	ts := []syscall.Timespec{
		syscall.NsecToTimespec(atime.UnixNano()),
		syscall.NsecToTimespec(mtime.UnixNano()),
	}
	p, err := syscall.BytePtrFromString(path)
	if err != nil {
		return errnoRet(err)
	}
	_, _, errno := syscall.Syscall6(syscall.SYS_UTIMENSAT,
		uintptr(^uint(99)), // AT_FDCWD, -100 as an unsigned word
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&ts[0])),
		uintptr(atSymlinkNoFollow), 0, 0)
	if errno != 0 {
		return errnoRet(errno)
	}
	return 0
}
