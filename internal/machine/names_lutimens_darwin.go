//go:build darwin || ios

package machine

import (
	"syscall"
	"time"
	"unsafe"
)

// lutimens sets a symlink's own times through the host utimensat
// with AT_SYMLINK_NOFOLLOW, the one form os.Chtimes cannot express.
// Go's syscall package does not name the Darwin utimensat number,
// so it is given literally: 472 in the host's BSD syscall table,
// the same on macOS and iOS, Intel and Apple silicon.
const sysUtimensatDarwin = 472

func lutimens(path string, atime, mtime time.Time) uint64 {
	ts := []syscall.Timespec{
		syscall.NsecToTimespec(atime.UnixNano()),
		syscall.NsecToTimespec(mtime.UnixNano()),
	}
	p, err := syscall.BytePtrFromString(path)
	if err != nil {
		return errnoRet(err)
	}
	_, _, errno := syscall.Syscall6(sysUtimensatDarwin,
		uintptr(^uint(99)), // AT_FDCWD, -100 as an unsigned word
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&ts[0])),
		uintptr(atSymlinkNoFollow), 0, 0)
	if errno != 0 {
		return errnoRet(errno)
	}
	return 0
}
