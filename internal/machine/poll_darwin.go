//go:build darwin || ios

package machine

import "syscall"

// socketPollMask asks the host kernel for a socket's readiness with
// a zero-timeout select, as on Linux; Darwin's Select returns only
// an error, and its FdSet is [32]int32, not [16]int64.
func (d *fileDesc) socketPollMask() uint16 {
	fd := d.sock.fd
	if fd >= 1024 {
		return 0
	}
	rfds := &syscall.FdSet{}
	wfds := &syscall.FdSet{}
	efds := &syscall.FdSet{}
	fdSetDarwin(rfds, fd)
	fdSetDarwin(wfds, fd)
	fdSetDarwin(efds, fd)
	tv := syscall.Timeval{Sec: 0, Usec: 0}
	if err := syscall.Select(fd+1, rfds, wfds, efds, &tv); err != nil {
		return 0
	}
	var r uint16
	if fdIsSetDarwin(rfds, fd) {
		r |= pollIn
	}
	if fdIsSetDarwin(wfds, fd) {
		r |= pollOut
	}
	if fdIsSetDarwin(efds, fd) {
		r |= pollErr
	}
	return r
}

func fdSetDarwin(s *syscall.FdSet, fd int) {
	s.Bits[fd/32] |= 1 << (uint(fd) % 32)
}

func fdIsSetDarwin(s *syscall.FdSet, fd int) bool {
	return s.Bits[fd/32]&(1<<(uint(fd)%32)) != 0
}
