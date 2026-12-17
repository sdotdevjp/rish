//go:build js || ios

package machine

// There are no host sockets behind this build: in a browser there
// is no host at all, and on iOS the host socket layer is written
// against the Linux syscall ABI (Select's return values, Accept4,
// the FdSet layout), which Darwin does not share. Every socket
// syscall returns ENOSYS, as an unknown syscall does, so guests
// that probe for sockets degrade exactly as they do on a kernel
// without them.

func (m *Machine) socket(domain, typ, protocol uint64) uint64 { return enosys }

func (m *Machine) socketpair(domain, typ, protocol, svAddr uint64) uint64 {
	return enosys
}

func (m *Machine) bind(fd, addr, addrlen uint64) uint64    { return enosys }
func (m *Machine) connect(fd, addr, addrlen uint64) uint64 { return enosys }
func (m *Machine) listen(fd, backlog uint64) uint64        { return enosys }

func (m *Machine) accept4(fd, addr, addrlenAddr, flags uint64) uint64 {
	return enosys
}

func (m *Machine) sockname(fd, addr, addrlenAddr uint64, peer bool) uint64 {
	return enosys
}

func (m *Machine) sendto(fd, buf, length, flags, destAddr, destLen uint64) uint64 {
	return enosys
}

func (m *Machine) recvfrom(fd, buf, length, flags, srcAddr, srcLenAddr uint64) uint64 {
	return enosys
}

func (m *Machine) setsockopt(fd, level, optname, optval, optlen uint64) uint64 {
	return enosys
}

func (m *Machine) getsockopt(fd, level, optname, optval, optlenAddr uint64) uint64 {
	return enosys
}

func (m *Machine) shutdown(fd, how uint64) uint64           { return enosys }
func (m *Machine) sendmsg(fd, msgAddr, flags uint64) uint64 { return enosys }
func (m *Machine) recvmsg(fd, msgAddr, flags uint64) uint64 { return enosys }
