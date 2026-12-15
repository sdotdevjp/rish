package machine

import "syscall"

// ppoll (asm-generic syscall 73) is the only poll-style syscall on
// RISC-V Linux: the asm-generic table has no legacy poll entry, and
// musl's poll() is a thin wrapper over ppoll with a null signal mask.
// The mask argument is accepted and ignored: ppoll never waits here
// (see below), so the temporary mask a blocking ppoll would install
// has no observable effect, and pending signals are delivered at
// rt_sigprocmask / rt_sigreturn instead.
//
// Readiness follows Linux for the descriptor kinds rish has. The one
// deliberate divergence is the wait itself: execution is sequential —
// no other process can run while the guest waits, and pipes are
// in-memory buffers — so a descriptor that is not ready now can never
// become ready by waiting. ppoll therefore never blocks: with
// nothing ready it returns 0 at once, as if the timeout had already
// expired, whatever timeout the guest asked for. Blocking would
// deadlock the only process there is.
//
// struct pollfd is 8 bytes: int32 fd, int16 events, int16 revents.

const (
	pollIn   = 0x0001
	pollOut  = 0x0004
	pollErr  = 0x0008
	pollHup  = 0x0010
	pollNval = 0x0020
)

// pollMask reports the events that could be returned for d before
// the guest's requested set is applied: POLLIN/POLLOUT are filtered
// by it, POLLERR/POLLHUP are not.
func (d *fileDesc) pollMask() uint16 {
	switch d.kind {
	case descStdin:
		// Data or EOF: a read on the stdin buffer never blocks.
		return pollIn
	case descOutput:
		return pollOut
	case descFile:
		// Regular files and directories are always ready, even at
		// EOF, as on Linux.
		return pollIn | pollOut
	case descPipeRead:
		var r uint16
		if len(d.pipe.data) > 0 {
			r |= pollIn
		}
		if d.pipe.writers == 0 {
			r |= pollHup
		}
		return r
	case descPipeWrite:
		if d.pipe.readers == 0 {
			// Linux reports POLLERR, and POLLOUT too since the
			// (here unbounded) buffer always has room.
			return pollErr | pollOut
		}
		return pollOut
	case descSocket:
		// Sockets are host sockets: ask the host kernel with a
		// zero-timeout select. A listener with a queued
		// connection reads as POLLIN, a stream socket with no
		// readers left reads as POLLERR via the except set.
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
	return pollErr
}

func fdSet(s *syscall.FdSet, fd int) {
	s.Bits[fd/64] |= 1 << (uint(fd) % 64)
}

func fdIsSet(s *syscall.FdSet, fd int) bool {
	return s.Bits[fd/64]&(1<<(uint(fd)%64)) != 0
}

// ppoll serves syscall 73: ppoll(fds, nfds, timeout, sigmask, size).
// Only fds and nfds are used; see the package comment above for why
// the timeout never causes a wait.
func (m *Machine) ppoll(fdsAddr, nfds, timeoutAddr uint64) uint64 {
	if timeoutAddr != 0 {
		// The kernel copies the timespec in even when it ends up
		// not waiting; a bad pointer is EFAULT.
		if _, err := m.Mem.ReadUint64(timeoutAddr); err != nil {
			return efault
		}
	}
	var ready uint64
	for i := uint64(0); i < nfds; i++ {
		addr := fdsAddr + i*8
		fdBits, err := m.Mem.ReadUint32(addr)
		if err != nil {
			return efault
		}
		events, err := m.Mem.ReadUint16(addr + 4)
		if err != nil {
			return efault
		}
		var revents uint16
		if fd := int32(fdBits); fd >= 0 {
			if d := m.desc(uint64(fd)); d == nil {
				revents = pollNval
			} else {
				mask := d.pollMask()
				revents = mask & events & (pollIn | pollOut)
				revents |= mask & (pollErr | pollHup)
			}
		}
		// A negative fd is ignored, with revents zeroed, as on Linux.
		if err := m.Mem.WriteUint16(addr+6, revents); err != nil {
			return efault
		}
		if revents != 0 {
			ready++
		}
	}
	return ready
}
