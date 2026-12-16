package machine

// Sockets are host-backed on native hosts: a guest socket is a real
// host socket, and the host kernel provides the protocol semantics.
// On WebAssembly there is no host socket API, so the socket syscalls
// return ENOSYS there (see socket_js.go); the shared code here is
// the syscall numbers, the descriptor bookkeeping and the msghdr
// iovec gathering every host shares.
//
// Syscall numbers follow the asm-generic ABI used by RISC-V Linux:
// socket=198, socketpair=199, bind=200, listen=201, accept=202,
// connect=203, getsockname=204, getpeername=205, sendto=206,
// recvfrom=207, setsockopt=208, getsockopt=209, shutdown=210,
// sendmsg=211, recvmsg=212, accept4=242. musl builds send() on
// sendto and recv() on recvfrom, and its accept() is the accept
// syscall (accept4 only backs the accept4() library call).
//
// struct sockaddr_in is 16 bytes: family (u16, native order), port
// (u16, network order), address (4 bytes, network order), 8 zero
// bytes. sockaddr_in6 is 28 bytes and sockaddr_un 2 + the path.

const (
	SysSocket      = 198
	SysSocketpair  = 199
	SysBind        = 200
	SysListen      = 201
	SysAccept      = 202
	SysConnect     = 203
	SysGetsockname = 204
	SysGetpeername = 205
	SysSendto      = 206
	SysRecvfrom    = 207
	SysSetsockopt  = 208
	SysGetsockopt  = 209
	SysShutdown    = 210
	SysSendmsg     = 211
	SysRecvmsg     = 212
	SysAccept4     = 242
)

const (
	afUnix  = 1
	afInet  = 2
	afInet6 = 10

	sockStream   = 1
	sockDgram    = 2
	sockNonblock = 0o4000    // 0x800
	sockCloexec  = 0o2000000 // 0x80000
	sockTypeMask = 0xf
)

// socketState is the host side of a socket description.
type socketState struct {
	fd     int // host socket descriptor
	family int
}

// installFd puts d on the lowest free guest descriptor and returns it.

func (m *Machine) installFd(d *fileDesc) uint64 {
	m.fdsInit()
	fd := uint64(0)
	for m.fds[fd] != nil {
		fd++
	}
	m.fds[fd] = d
	return fd
}

// sockDesc returns the socket description behind fd, or an errno.

func (m *Machine) sockDesc(fd uint64) (*fileDesc, uint64) {
	d := m.desc(fd)
	if d == nil {
		return nil, ebadf
	}
	if d.kind != descSocket {
		return nil, ^uint64(87) // -ENOTSOCK (88)
	}
	return d, 0
}

// parseSockType splits a socket(2) type argument into its base type
// and the SOCK_NONBLOCK / SOCK_CLOEXEC flags.

func parseSockType(typ uint64) (base int, nonblock bool, ret uint64) {
	if typ&^(sockTypeMask|sockNonblock|sockCloexec) != 0 {
		return 0, false, einval
	}
	return int(typ & sockTypeMask), typ&sockNonblock != 0, 0
}

func (m *Machine) gatherIov(iovAddr, iovlen uint64) ([]byte, uint64) {
	var out []byte
	for i := uint64(0); i < iovlen; i++ {
		base, err := m.Mem.ReadUint64(iovAddr + i*16)
		if err != nil {
			return nil, efault
		}
		length, err := m.Mem.ReadUint64(iovAddr + i*16 + 8)
		if err != nil {
			return nil, efault
		}
		if length == 0 {
			continue
		}
		tmp := make([]byte, length)
		if err := m.Mem.ReadBytes(base, tmp); err != nil {
			return nil, efault
		}
		out = append(out, tmp...)
	}
	return out, 0
}
