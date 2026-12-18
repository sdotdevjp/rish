//go:build js

package machine

// There are no host sockets behind this build: in a browser there
// is no host at all. Every socket syscall returns ENOSYS, as an
// unknown syscall does, so guests that probe for sockets degrade
// exactly as they do on a kernel without them. (Native hosts,
// including iOS, use socket_host.go with the ABI translation in
// socket_abi_*.go.)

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
