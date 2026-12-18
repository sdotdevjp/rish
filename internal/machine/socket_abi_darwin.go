//go:build darwin || ios

package machine

import (
	"encoding/binary"
	"errors"
	"syscall"
	"unsafe"
)

// The host is Darwin (macOS development or iOS), whose socket layer
// is BSD: most calls exist, but the numeric ABI differs from the
// guest's Linux ABI, so families, socket options, message flags and
// errno numbers are translated here. Only two calls are missing
// outright: Accept4 (Accept plus explicit flag setting, not atomic)
// and a Select that reports a count (see poll_darwin.go).

// Darwin has no abstract unix sockets: a leading NUL in a guest
// sockaddr_un is refused rather than treated as a path character.
const hostAbstractUnix = false

// Guest (Linux asm-generic) socket option levels.
const (
	guestSOLSocket  = 1
	guestIPProtoIP  = 0
	guestIPProtoTCP = 6
	guestIPProtoUDP = 17
	guestIPProtoV6  = 41
)

// Guest (Linux) SOL_SOCKET option numbers whose host numbers differ.
const (
	guestSODebug      = 1
	guestSOReuseAddr  = 2
	guestSOType       = 3
	guestSOError      = 4
	guestSODontRoute  = 5
	guestSOBroadcast  = 6
	guestSOSndBuf     = 7
	guestSORcvBuf     = 8
	guestSOKeepAlive  = 9
	guestSOOOBInline  = 10
	guestSOLinger     = 13
	guestSOReusePort  = 15
	guestSORcvLowat   = 18
	guestSOSndLowat   = 19
	guestSORcvTimeo   = 20
	guestSOSndTimeo   = 21
	guestSOAcceptConn = 30
)

func hostFamily(guest int) (int, bool) {
	switch guest {
	case afUnix:
		return syscall.AF_UNIX, true
	case afInet:
		return syscall.AF_INET, true
	case afInet6:
		return syscall.AF_INET6, true // 30 on Darwin, 10 for the guest
	}
	return 0, false
}

func hostSockopt(level, optname uint64) (int, int, bool) {
	switch level {
	case guestSOLSocket:
		host, ok := map[uint64]int{
			guestSODebug:      syscall.SO_DEBUG,
			guestSOReuseAddr:  syscall.SO_REUSEADDR,
			guestSOType:       syscall.SO_TYPE,
			guestSOError:      syscall.SO_ERROR,
			guestSODontRoute:  syscall.SO_DONTROUTE,
			guestSOBroadcast:  syscall.SO_BROADCAST,
			guestSOSndBuf:     syscall.SO_SNDBUF,
			guestSORcvBuf:     syscall.SO_RCVBUF,
			guestSOKeepAlive:  syscall.SO_KEEPALIVE,
			guestSOOOBInline:  syscall.SO_OOBINLINE,
			guestSOLinger:     syscall.SO_LINGER,
			guestSOReusePort:  syscall.SO_REUSEPORT,
			guestSORcvLowat:   syscall.SO_RCVLOWAT,
			guestSOSndLowat:   syscall.SO_SNDLOWAT,
			guestSORcvTimeo:   syscall.SO_RCVTIMEO,
			guestSOSndTimeo:   syscall.SO_SNDTIMEO,
			guestSOAcceptConn: syscall.SO_ACCEPTCONN,
		}[optname]
		return syscall.SOL_SOCKET, host, ok
	case guestIPProtoIP:
		switch optname {
		case 1: // IP_TOS: guest 1, Darwin 3
			return syscall.IPPROTO_IP, syscall.IP_TOS, true
		case 2: // IP_TTL: guest 2, Darwin 4
			return syscall.IPPROTO_IP, syscall.IP_TTL, true
		}
		return syscall.IPPROTO_IP, int(optname), true
	case guestIPProtoTCP:
		return syscall.IPPROTO_TCP, int(optname), true
	case guestIPProtoUDP:
		return guestIPProtoUDP, int(optname), true
	case guestIPProtoV6:
		if optname == 26 { // IPV6_V6ONLY: guest 26, Darwin 27
			return syscall.IPPROTO_IPV6, syscall.IPV6_V6ONLY, true
		}
		return syscall.IPPROTO_IPV6, int(optname), true
	}
	return int(level), int(optname), true
}

// guestTimeval converts a Linux timeval (two int64s) to a Darwin
// timeval (int64 seconds, int32 microseconds) and back.
func fixupSetsockoptValue(level, optname uint64, val []byte) []byte {
	if level == guestSOLSocket &&
		(optname == guestSORcvTimeo || optname == guestSOSndTimeo) &&
		len(val) == 16 {
		out := make([]byte, 16)
		copy(out[0:8], val[0:8])
		binary.LittleEndian.PutUint32(out[8:], uint32(binary.LittleEndian.Uint64(val[8:])))
		return out
	}
	return val
}

func fixupGetsockoptValue(level, optname uint64, val []byte) []byte {
	if level == guestSOLSocket && optname == guestSOError && len(val) >= 4 {
		host := int(int32(binary.LittleEndian.Uint32(val)))
		if linux, ok := darwinToLinuxErrno[host]; ok {
			binary.LittleEndian.PutUint32(val, uint32(int32(linux)))
		}
		return val
	}
	if level == guestSOLSocket &&
		(optname == guestSORcvTimeo || optname == guestSOSndTimeo) &&
		len(val) == 16 {
		out := make([]byte, 16)
		copy(out[0:8], val[0:8])
		binary.LittleEndian.PutUint64(out[8:], uint64(int32(binary.LittleEndian.Uint32(val[8:]))))
		return out
	}
	return val
}

// Guest (Linux) message flags to Darwin's. MSG_NOSIGNAL and
// MSG_MORE have no Darwin flag: the first is dropped (a Go process
// already turns SIGPIPE on a socket descriptor into EPIPE instead
// of dying), the second is only a send hint.
func hostMsgFlags(guest uint64) int {
	var out int
	if guest&0x1 != 0 { // MSG_OOB
		out |= syscall.MSG_OOB
	}
	if guest&0x2 != 0 { // MSG_PEEK
		out |= syscall.MSG_PEEK
	}
	if guest&0x4 != 0 { // MSG_DONTROUTE
		out |= syscall.MSG_DONTROUTE
	}
	if guest&0x8 != 0 { // MSG_CTRUNC
		out |= syscall.MSG_CTRUNC
	}
	if guest&0x20 != 0 { // MSG_TRUNC
		out |= syscall.MSG_TRUNC
	}
	if guest&0x40 != 0 { // MSG_DONTWAIT
		out |= syscall.MSG_DONTWAIT
	}
	if guest&0x80 != 0 { // MSG_EOR
		out |= syscall.MSG_EOR
	}
	if guest&0x100 != 0 { // MSG_WAITALL
		out |= syscall.MSG_WAITALL
	}
	return out
}

func hostAccept(fd int, flags uint64) (int, syscall.Sockaddr, error) {
	nfd, sa, err := syscall.Accept(fd)
	if err != nil {
		return 0, nil, err
	}
	if flags&sockNonblock != 0 {
		if err := syscall.SetNonblock(nfd, true); err != nil {
			syscall.Close(nfd)
			return 0, nil, err
		}
	}
	if flags&sockCloexec != 0 {
		syscall.CloseOnExec(nfd)
	}
	return nfd, sa, nil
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
	n := uint32(len(val)) // Darwin's socklen_t is 32-bit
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

// darwinToLinuxErrno maps host errno numbers to the guest's
// asm-generic numbers, for the errors socket work produces.
var darwinToLinuxErrno = map[int]int{
	int(syscall.EPERM):           1,
	int(syscall.ENOENT):          2,
	int(syscall.EINTR):           4,
	int(syscall.EIO):             5,
	int(syscall.EBADF):           9,
	int(syscall.EAGAIN):          11,
	int(syscall.ENOMEM):          12,
	int(syscall.EACCES):          13,
	int(syscall.EFAULT):          14,
	int(syscall.EBUSY):           16,
	int(syscall.EEXIST):          17,
	int(syscall.ENOTDIR):         20,
	int(syscall.EISDIR):          21,
	int(syscall.EINVAL):          22,
	int(syscall.ENFILE):          23,
	int(syscall.EMFILE):          24,
	int(syscall.ENOSPC):          28,
	int(syscall.EPIPE):           32,
	int(syscall.ERANGE):          34,
	int(syscall.EDEADLK):         35,
	int(syscall.ENAMETOOLONG):    36,
	int(syscall.ENOTEMPTY):       39,
	int(syscall.ELOOP):           40,
	int(syscall.EPROTO):          71,
	int(syscall.EOVERFLOW):       75,
	int(syscall.EILSEQ):          84,
	int(syscall.ENOTSOCK):        88,
	int(syscall.EDESTADDRREQ):    89,
	int(syscall.EMSGSIZE):        90,
	int(syscall.EPROTOTYPE):      92,
	int(syscall.ENOPROTOOPT):     92,
	int(syscall.EPROTONOSUPPORT): 93,
	int(syscall.ESOCKTNOSUPPORT): 94,
	int(syscall.EOPNOTSUPP):      95,
	int(syscall.EPFNOSUPPORT):    96,
	int(syscall.EAFNOSUPPORT):    97,
	int(syscall.EADDRINUSE):      98,
	int(syscall.EADDRNOTAVAIL):   99,
	int(syscall.ENETDOWN):        100,
	int(syscall.ENETUNREACH):     101,
	int(syscall.ENETRESET):       102,
	int(syscall.ECONNABORTED):    103,
	int(syscall.ECONNRESET):      104,
	int(syscall.ENOBUFS):         105,
	int(syscall.EISCONN):         106,
	int(syscall.ENOTCONN):        107,
	int(syscall.ESHUTDOWN):       108,
	int(syscall.ETOOMANYREFS):    109,
	int(syscall.ETIMEDOUT):       110,
	int(syscall.ECONNREFUSED):    111,
	int(syscall.EHOSTDOWN):       112,
	int(syscall.EHOSTUNREACH):    113,
	int(syscall.EALREADY):        114,
	int(syscall.EINPROGRESS):     115,
	int(syscall.ESTALE):          116,
	int(syscall.EDQUOT):          122,
	int(syscall.ECANCELED):       125,
}

func sockErrnoRet(err error) uint64 {
	var errno syscall.Errno
	if errors.As(err, &errno) && errno != 0 {
		if linux, ok := darwinToLinuxErrno[int(errno)]; ok {
			return ^uint64(uint64(linux) - 1)
		}
	}
	return errnoRet(err)
}
