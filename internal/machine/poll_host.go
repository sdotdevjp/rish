//go:build linux || android

package machine

import "syscall"

// socketPollMask asks the host kernel for a socket's readiness with
// a zero-timeout select. A listener with a queued connection reads
// as POLLIN, a stream socket with no readers left reads as POLLERR
// via the except set.
func (d *fileDesc) socketPollMask() uint16 {
	fd := d.sock.fd
	rfds := &syscall.FdSet{}
	wfds := &syscall.FdSet{}
	efds := &syscall.FdSet{}
	fdSet(rfds, fd)
	fdSet(wfds, fd)
	fdSet(efds, fd)
	tv := syscall.Timeval{Sec: 0, Usec: 0}
	n, err := syscall.Select(fd+1, rfds, wfds, efds, &tv)
	if err != nil || n == 0 {
		return 0
	}
	var r uint16
	if fdIsSet(rfds, fd) {
		r |= pollIn
	}
	if fdIsSet(wfds, fd) {
		r |= pollOut
	}
	if fdIsSet(efds, fd) {
		r |= pollErr
	}
	return r
}

func fdSet(s *syscall.FdSet, fd int) {
	s.Bits[fd/64] |= 1 << (uint(fd) % 64)
}

func fdIsSet(s *syscall.FdSet, fd int) bool {
	return s.Bits[fd/64]&(1<<(uint(fd)%64)) != 0
}
