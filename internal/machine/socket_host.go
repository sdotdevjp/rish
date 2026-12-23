//go:build !js

package machine

import (
	"encoding/binary"
	"os"
	"syscall"
)

const (
	eafnosupport = ^uint64(96) // -EAFNOSUPPORT (97)
	enoprotoopt  = ^uint64(91) // -ENOPROTOOPT (92)
)

// Host calls go through the translation in socket_abi_*.go: on a
// Linux host it is the identity, on Darwin (macOS / iOS) it maps
// the guest's families, option numbers, message flags and errno
// numbers to the host's, and supplies the calls Darwin lacks.

func (m *Machine) socket(domain, typ, protocol uint64) uint64 {
	base, nonblock, ret := parseSockType(typ)
	if ret != 0 {
		return ret
	}
	hf, ok := hostFamily(int(domain))
	if !ok {
		return eafnosupport
	}
	fd, err := syscall.Socket(hf, base, int(protocol))
	if err != nil {
		return sockErrnoRet(err)
	}
	if nonblock {
		if err := syscall.SetNonblock(fd, true); err != nil {
			syscall.Close(fd)
			return sockErrnoRet(err)
		}
	}
	return m.installFd(&fileDesc{
		kind: descSocket, name: "socket", refs: 1,
		sock: &socketState{fd: fd, family: int(domain)},
	})
}

func (m *Machine) socketpair(domain, typ, protocol, svAddr uint64) uint64 {
	base, nonblock, ret := parseSockType(typ)
	if ret != 0 {
		return ret
	}
	hf, ok := hostFamily(int(domain))
	if !ok {
		return eafnosupport
	}
	fds, err := syscall.Socketpair(hf, base, int(protocol))
	if err != nil {
		return sockErrnoRet(err)
	}
	for i, hfd := range fds {
		if nonblock {
			syscall.SetNonblock(hfd, true)
		}
		_ = i
	}
	var buf [8]byte
	for i, hfd := range fds {
		d := &fileDesc{
			kind: descSocket, name: "socketpair", refs: 1,
			sock: &socketState{fd: hfd, family: int(domain)},
		}
		binary.LittleEndian.PutUint32(buf[i*4:], uint32(m.installFd(d)))
	}
	if err := m.Mem.WriteBytes(svAddr, buf[:]); err != nil {
		return efault
	}
	return 0
}

// guestSockaddr converts a guest sockaddr to a host Sockaddr.

func (m *Machine) guestSockaddr(addr, addrlen uint64) (syscall.Sockaddr, uint64) {
	if addrlen < 2 || addrlen > 128 {
		return nil, einval
	}
	raw := make([]byte, addrlen)
	if err := m.Mem.ReadBytes(addr, raw); err != nil {
		return nil, efault
	}
	family := int(binary.LittleEndian.Uint16(raw))
	switch family {
	case afInet:
		if addrlen < 16 {
			return nil, einval
		}
		sa := &syscall.SockaddrInet4{
			Port: int(binary.BigEndian.Uint16(raw[2:])),
		}
		copy(sa.Addr[:], raw[4:8])
		return sa, 0
	case afInet6:
		if addrlen < 28 {
			return nil, einval
		}
		sa := &syscall.SockaddrInet6{
			Port:   int(binary.BigEndian.Uint16(raw[2:])),
			ZoneId: binary.LittleEndian.Uint32(raw[24:]),
		}
		copy(sa.Addr[:], raw[8:24])
		return sa, 0
	case afUnix:
		name := raw[2:]
		if len(name) > 0 && name[0] == 0 {
			if !hostAbstractUnix {
				return nil, eopnotsupp
			}
			// Abstract socket: Go spells it with a leading '@'.
			end := 1
			for end < len(name) && name[end] != 0 {
				end++
			}
			return &syscall.SockaddrUnix{Name: "@" + string(name[1:end])}, 0
		}
		end := 0
		for end < len(name) && name[end] != 0 {
			end++
		}
		path := string(name[:end])
		if m.Root != "" && path != "" {
			// A unix socket in a guest root lives inside the root.
			if path[0] == '/' {
				path = m.Root + path
			} else {
				path = m.Root + "/" + m.guestCwdPath() + "/" + path
			}
		}
		return &syscall.SockaddrUnix{Name: path}, 0
	}
	return nil, eafnosupport
}

// sockaddrBytes renders a host Sockaddr in guest layout.

func sockaddrBytes(sa syscall.Sockaddr) []byte {
	switch s := sa.(type) {
	case *syscall.SockaddrInet4:
		b := make([]byte, 16)
		binary.LittleEndian.PutUint16(b[0:], afInet)
		binary.BigEndian.PutUint16(b[2:], uint16(s.Port))
		copy(b[4:8], s.Addr[:])
		return b
	case *syscall.SockaddrInet6:
		b := make([]byte, 28)
		binary.LittleEndian.PutUint16(b[0:], afInet6)
		binary.BigEndian.PutUint16(b[2:], uint16(s.Port))
		copy(b[8:24], s.Addr[:])
		binary.LittleEndian.PutUint32(b[24:], s.ZoneId)
		return b
	case *syscall.SockaddrUnix:
		if len(s.Name) > 0 && s.Name[0] == '@' {
			b := make([]byte, 2+len(s.Name)-1)
			binary.LittleEndian.PutUint16(b[0:], afUnix)
			copy(b[3:], s.Name[1:])
			return b
		}
		b := make([]byte, 2+len(s.Name)+1)
		binary.LittleEndian.PutUint16(b[0:], afUnix)
		copy(b[2:], s.Name)
		return b
	}
	return []byte{0, 0}
}

// writeSockaddr copies sa to the guest address buffer at addr, whose
// capacity is *addrlenAddr; the full length is written back, as the
// kernel does. A null addr (or addrlenAddr) writes nothing.

func (m *Machine) writeSockaddr(addr, addrlenAddr uint64, sa syscall.Sockaddr) uint64 {
	if addr == 0 || addrlenAddr == 0 {
		return 0
	}
	cap, err := m.Mem.ReadUint32(addrlenAddr)
	if err != nil {
		return efault
	}
	b := sockaddrBytes(sa)
	n := int(cap)
	if n > len(b) {
		n = len(b)
	}
	if n > 0 {
		if err := m.Mem.WriteBytes(addr, b[:n]); err != nil {
			return efault
		}
	}
	if err := m.Mem.WriteUint32(addrlenAddr, uint32(len(b))); err != nil {
		return efault
	}
	return 0
}

func (m *Machine) bind(fd, addr, addrlen uint64) uint64 {
	d, ret := m.sockDesc(fd)
	if ret != 0 {
		return ret
	}
	sa, ret := m.guestSockaddr(addr, addrlen)
	if ret != 0 {
		return ret
	}
	if err := syscall.Bind(d.sock.fd, sa); err != nil {
		return sockErrnoRet(err)
	}
	if u, ok := sa.(*syscall.SockaddrUnix); ok && u.Name != "" && u.Name[0] != '@' {
		// Binding a pathname unix socket creates a filesystem
		// node whose mode the kernel sets to 0777 & ~umask. The
		// host applied its own process umask instead; set the
		// guest's result. An abstract socket (Name starts with
		// '@' in Go's representation) has no node to chmod.
		if err := os.Chmod(u.Name, os.FileMode(m.createMode(0o777))); err != nil {
			return sockErrnoRet(err)
		}
	}
	return 0
}

func (m *Machine) connect(fd, addr, addrlen uint64) uint64 {
	d, ret := m.sockDesc(fd)
	if ret != 0 {
		return ret
	}
	sa, ret := m.guestSockaddr(addr, addrlen)
	if ret != 0 {
		return ret
	}
	if err := syscall.Connect(d.sock.fd, sa); err != nil {
		return sockErrnoRet(err)
	}
	return 0
}

func (m *Machine) listen(fd, backlog uint64) uint64 {
	d, ret := m.sockDesc(fd)
	if ret != 0 {
		return ret
	}
	if err := syscall.Listen(d.sock.fd, int(backlog)); err != nil {
		return sockErrnoRet(err)
	}
	return 0
}

func (m *Machine) accept4(fd, addr, addrlenAddr, flags uint64) uint64 {
	d, ret := m.sockDesc(fd)
	if ret != 0 {
		return ret
	}
	if flags&^(sockNonblock|sockCloexec) != 0 {
		return einval
	}
	nfd, sa, err := hostAccept(d.sock.fd, flags)
	if err != nil {
		return sockErrnoRet(err)
	}
	if ret := m.writeSockaddr(addr, addrlenAddr, sa); ret != 0 {
		syscall.Close(nfd)
		return ret
	}
	family := d.sock.family
	return m.installFd(&fileDesc{
		kind: descSocket, name: "socket", refs: 1,
		sock: &socketState{fd: nfd, family: family},
	})
}

func (m *Machine) sockname(fd, addr, addrlenAddr uint64, peer bool) uint64 {
	d, ret := m.sockDesc(fd)
	if ret != 0 {
		return ret
	}
	var sa syscall.Sockaddr
	var err error
	if peer {
		sa, err = syscall.Getpeername(d.sock.fd)
	} else {
		sa, err = syscall.Getsockname(d.sock.fd)
	}
	if err != nil {
		return sockErrnoRet(err)
	}
	return m.writeSockaddr(addr, addrlenAddr, sa)
}

func (m *Machine) sendto(fd, buf, length, flags, destAddr, destLen uint64) uint64 {
	d, ret := m.sockDesc(fd)
	if ret != 0 {
		// sendto on a non-socket is ENOTSOCK only when the
		// descriptor is open; write(2) covers the rest.
		if d2 := m.desc(fd); d2 != nil {
			return ret
		}
		return ebadf
	}
	tmp := make([]byte, length)
	if err := m.Mem.ReadBytes(buf, tmp); err != nil {
		return efault
	}
	var err error
	if destAddr != 0 {
		var sa syscall.Sockaddr
		sa, ret = m.guestSockaddr(destAddr, destLen)
		if ret != 0 {
			return ret
		}
		err = syscall.Sendto(d.sock.fd, tmp, hostMsgFlags(flags), sa)
	} else {
		err = syscall.Sendto(d.sock.fd, tmp, hostMsgFlags(flags), nil)
	}
	if err != nil {
		return sockErrnoRet(err)
	}
	return length
}

func (m *Machine) recvfrom(fd, buf, length, flags, srcAddr, srcLenAddr uint64) uint64 {
	d, ret := m.sockDesc(fd)
	if ret != 0 {
		if d2 := m.desc(fd); d2 != nil {
			return ret
		}
		return ebadf
	}
	tmp := make([]byte, length)
	n, sa, err := syscall.Recvfrom(d.sock.fd, tmp, hostMsgFlags(flags))
	if err != nil {
		return sockErrnoRet(err)
	}
	if n > 0 {
		if err := m.Mem.WriteBytes(buf, tmp[:n]); err != nil {
			return efault
		}
	}
	if sa != nil {
		if ret := m.writeSockaddr(srcAddr, srcLenAddr, sa); ret != 0 {
			return ret
		}
	}
	return uint64(n)
}

// setsockopt / getsockopt pass the guest's option buffer to the
// host kernel through rawSetsockopt / rawGetsockopt: on a Linux
// host the option numbers and layouts are the guest's own; on
// Darwin hostSockopt translates the numbers and the fixup hooks
// translate the values whose layouts differ (SO_ERROR's errno,
// the SO_*TIMEO timevals).

func (m *Machine) setsockopt(fd, level, optname, optval, optlen uint64) uint64 {
	d, ret := m.sockDesc(fd)
	if ret != 0 {
		return ret
	}
	if optlen > 4096 {
		return einval
	}
	var val []byte
	if optval != 0 && optlen > 0 {
		val = make([]byte, optlen)
		if err := m.Mem.ReadBytes(optval, val); err != nil {
			return efault
		}
	}
	hlevel, hopt, ok := hostSockopt(level, optname)
	if !ok {
		return enoprotoopt
	}
	val = fixupSetsockoptValue(level, optname, val)
	if err := rawSetsockopt(d.sock.fd, hlevel, hopt, val); err != nil {
		return sockErrnoRet(err)
	}
	return 0
}

func (m *Machine) getsockopt(fd, level, optname, optval, optlenAddr uint64) uint64 {
	d, ret := m.sockDesc(fd)
	if ret != 0 {
		return ret
	}
	optlen, err := m.Mem.ReadUint32(optlenAddr)
	if err != nil {
		return efault
	}
	if optlen > 4096 {
		return einval
	}
	hlevel, hopt, ok := hostSockopt(level, optname)
	if !ok {
		return enoprotoopt
	}
	val := make([]byte, optlen)
	n, rerr := rawGetsockopt(d.sock.fd, hlevel, hopt, val)
	if rerr != nil {
		return sockErrnoRet(rerr)
	}
	val = fixupGetsockoptValue(level, optname, val[:n])
	if optval != 0 && n > 0 {
		if err := m.Mem.WriteBytes(optval, val); err != nil {
			return efault
		}
	}
	if err := m.Mem.WriteUint32(optlenAddr, uint32(n)); err != nil {
		return efault
	}
	return 0
}

func (m *Machine) shutdown(fd, how uint64) uint64 {
	d, ret := m.sockDesc(fd)
	if ret != 0 {
		return ret
	}
	if err := syscall.Shutdown(d.sock.fd, int(how)); err != nil {
		return sockErrnoRet(err)
	}
	return 0
}

// msghdr layout on riscv64 (and the host): name ptr at 0, namelen
// u32 at 8, iov ptr at 16, iovlen at 24, control ptr at 32,
// controllen at 40, flags i32 at 48. Control data is not modelled:
// sendmsg drops it and recvmsg reports none, which is exact for
// guests that pass none (the common case).

func (m *Machine) sendmsg(fd, msgAddr, flags uint64) uint64 {
	d, ret := m.sockDesc(fd)
	if ret != 0 {
		return ret
	}
	nameAddr, err := m.Mem.ReadUint64(msgAddr)
	if err != nil {
		return efault
	}
	nameLen, err := m.Mem.ReadUint32(msgAddr + 8)
	if err != nil {
		return efault
	}
	iovAddr, err := m.Mem.ReadUint64(msgAddr + 16)
	if err != nil {
		return efault
	}
	iovlen, err := m.Mem.ReadUint64(msgAddr + 24)
	if err != nil {
		return efault
	}
	data, ret := m.gatherIov(iovAddr, iovlen)
	if ret != 0 {
		return ret
	}
	var serr error
	if nameAddr != 0 && nameLen > 0 {
		var sa syscall.Sockaddr
		sa, ret = m.guestSockaddr(nameAddr, uint64(nameLen))
		if ret != 0 {
			return ret
		}
		serr = syscall.Sendto(d.sock.fd, data, hostMsgFlags(flags), sa)
	} else {
		serr = syscall.Sendto(d.sock.fd, data, hostMsgFlags(flags), nil)
	}
	if serr != nil {
		return sockErrnoRet(serr)
	}
	return uint64(len(data))
}

func (m *Machine) recvmsg(fd, msgAddr, flags uint64) uint64 {
	d, ret := m.sockDesc(fd)
	if ret != 0 {
		return ret
	}
	nameAddr, err := m.Mem.ReadUint64(msgAddr)
	if err != nil {
		return efault
	}
	iovAddr, err := m.Mem.ReadUint64(msgAddr + 16)
	if err != nil {
		return efault
	}
	iovlen, err := m.Mem.ReadUint64(msgAddr + 24)
	if err != nil {
		return efault
	}
	// Total scatter space, and each iovec's extent for scattering.
	type iov struct{ base, length uint64 }
	var iovs []iov
	var total uint64
	for i := uint64(0); i < iovlen; i++ {
		base, err := m.Mem.ReadUint64(iovAddr + i*16)
		if err != nil {
			return efault
		}
		length, err := m.Mem.ReadUint64(iovAddr + i*16 + 8)
		if err != nil {
			return efault
		}
		iovs = append(iovs, iov{base, length})
		total += length
	}
	tmp := make([]byte, total)
	n, sa, err := syscall.Recvfrom(d.sock.fd, tmp, hostMsgFlags(flags))
	if err != nil {
		return sockErrnoRet(err)
	}
	got := n
	if uint64(got) > total {
		got = int(total)
	}
	off := 0
	for _, iv := range iovs {
		if off >= got {
			break
		}
		chunk := int(iv.length)
		if off+chunk > got {
			chunk = got - off
		}
		if chunk > 0 {
			if err := m.Mem.WriteBytes(iv.base, tmp[off:off+chunk]); err != nil {
				return efault
			}
			off += chunk
		}
	}
	if nameAddr != 0 && sa != nil {
		// msg_namelen is the in/out length at msgAddr+8.
		if ret := m.writeSockaddr(nameAddr, msgAddr+8, sa); ret != 0 {
			return ret
		}
	}
	// No control data is ever delivered; say so, and clear flags
	// except MSG_TRUNC when a datagram did not fit.
	if err := m.Mem.WriteUint64(msgAddr+40, 0); err != nil {
		return efault
	}
	var msgFlags uint32
	if n > got {
		msgFlags = 0x20 // MSG_TRUNC
	}
	if err := m.Mem.WriteUint32(msgAddr+48, msgFlags); err != nil {
		return efault
	}
	return uint64(n)
}
