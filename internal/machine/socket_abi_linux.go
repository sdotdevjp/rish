//go:build linux || android

package machine

import (
	"syscall"
	"unsafe"
)

// The host is a Linux kernel (a development host or Android), whose
// socket ABI is the guest's ABI: families, option numbers, message
// flags and errno numbers pass through unchanged.

const hostAbstractUnix = true

func hostFamily(guest int) (int, bool) {
	switch guest {
	case afUnix:
		return syscall.AF_UNIX, true
	case afInet:
		return syscall.AF_INET, true
	case afInet6:
		return syscall.AF_INET6, true
	}
	return 0, false
}

func hostSockopt(level, optname uint64) (int, int, bool) {
	return int(level), int(optname), true
}

// The guest's option value bytes are the host's bytes.
func fixupSetsockoptValue(level, optname uint64, val []byte) []byte { return val }
func fixupGetsockoptValue(level, optname uint64, val []byte) []byte { return val }

func hostMsgFlags(guest uint64) int { return int(guest) }

func hostAccept(fd int, flags uint64) (int, syscall.Sockaddr, error) {
	return syscall.Accept4(fd, int(flags))
}

func rawSetsockopt(fd, level, optname int, val []byte) error {
	var p unsafe.Pointer
	if len(val) > 0 {
		p = unsafe.Pointer(&val[0])
	}
	_, _, errno := syscall.Syscall6(syscall.SYS_SETSOCKOPT,
		uintptr(fd), uintptr(level), uintptr(optname),
		uintptr(p), uintptr(len(val)), 0)
	if errno != 0 {
		return errno
	}
	return nil
}

func rawGetsockopt(fd, level, optname int, val []byte) (int, error) {
	n := uintptr(len(val))
	var p unsafe.Pointer
	if len(val) > 0 {
		p = unsafe.Pointer(&val[0])
	}
	_, _, errno := syscall.Syscall6(syscall.SYS_GETSOCKOPT,
		uintptr(fd), uintptr(level), uintptr(optname),
		uintptr(p), uintptr(unsafe.Pointer(&n)), 0)
	if errno != 0 {
		return 0, errno
	}
	return int(n), nil
}

func sockErrnoRet(err error) uint64 { return errnoRet(err) }
