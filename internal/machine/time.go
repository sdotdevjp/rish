package machine

import "time"

// Time syscalls (asm-generic: nanosleep=101, gettimeofday=169,
// clock_gettime=113, clock_getres=114, clock_nanosleep=115).
// RISC-V Linux has no
// legacy time(2) syscall; musl's time(), gettimeofday() and
// clock_gettime() all reach the kernel through these.
//
// musl's clock_gettime falls back, when clock_gettime(CLOCK_REALTIME)
// returns ENOSYS, to gettimeofday — and on 64-bit targets that
// fallback ignores the second call's return value and converts
// whatever happens to be in the timeval. Leaving both unimplemented
// therefore did not fail cleanly: BusyBox date printed a garbage
// 1970 date built from uninitialised stack. Both are implemented
// here, from the host's clocks.
//
// struct timespec and struct timeval are both 16 bytes on RV64:
// two int64 fields (tv_sec, then tv_nsec or tv_usec).

const (
	clockRealtime         = 0
	clockMonotonic        = 1
	clockProcessCPUTimeID = 2
	clockThreadCPUTimeID  = 3
	clockMonotonicRaw     = 4
	clockRealtimeCoarse   = 5
	clockMonotonicCoarse  = 6
	clockBoottime         = 7
)

// monoBase anchors the monotonic clocks: CLOCK_MONOTONIC counts
// from an unspecified point, and the host process start is one.
// Go's time values carry a monotonic reading, so differences from
// this base are the host's monotonic clock, unaffected by wall
// clock adjustments.
var monoBase = time.Now()

// clockNow returns the current value of a guest clock as a
// duration since its epoch (the wall-clock epoch for
// CLOCK_REALTIME, monoBase for the monotonic family). The second
// result is false for a clock id Linux does not have.
//
// The CPU-time clocks report elapsed wall time since monoBase:
// rish executes guest instructions on the host thread that runs
// it, so elapsed and consumed time track each other, and no
// separate CPU accounting is kept. The COARSE and BOOTTIME
// variants share their base clock's value, as on Linux (BOOTTIME
// additionally counts suspend time, which a process that never
// suspends cannot observe).
func clockNow(id uint64) (time.Duration, bool) {
	switch id {
	case clockRealtime, clockRealtimeCoarse:
		now := time.Now()
		return time.Duration(now.Unix())*time.Second +
			time.Duration(now.Nanosecond()), true
	case clockMonotonic, clockMonotonicRaw, clockMonotonicCoarse,
		clockBoottime, clockProcessCPUTimeID, clockThreadCPUTimeID:
		return time.Since(monoBase), true
	}
	return 0, false
}

// writeTimespec stores a duration as a struct timespec at addr.
func (m *Machine) writeTimespec(addr uint64, d time.Duration) uint64 {
	sec := int64(d / time.Second)
	nsec := int64(d % time.Second)
	if nsec < 0 { // a pre-epoch realtime value: normalise like the kernel
		sec--
		nsec += int64(time.Second)
	}
	if err := m.Mem.WriteUint64(addr, uint64(sec)); err != nil {
		return efault
	}
	if err := m.Mem.WriteUint64(addr+8, uint64(nsec)); err != nil {
		return efault
	}
	return 0
}

// readTimespec loads the struct timespec at addr.
func (m *Machine) readTimespec(addr uint64) (sec, nsec int64, ok bool) {
	s, err := m.Mem.ReadUint64(addr)
	if err != nil {
		return 0, 0, false
	}
	n, err := m.Mem.ReadUint64(addr + 8)
	if err != nil {
		return 0, 0, false
	}
	return int64(s), int64(n), true
}

// clockGettime serves syscall 113: clock_gettime(clockid, tp).
func (m *Machine) clockGettime(id, addr uint64) uint64 {
	now, ok := clockNow(id)
	if !ok {
		return einval
	}
	return m.writeTimespec(addr, now)
}

// clockGetres serves syscall 114: clock_getres(clockid, res). A
// null res is not an error: the call just reports success. The
// fine clocks resolve to 1ns, as Linux reports with high-resolution
// timers; the COARSE clocks resolve to one 1ms tick.
func (m *Machine) clockGetres(id, addr uint64) uint64 {
	if _, ok := clockNow(id); !ok {
		return einval
	}
	if addr == 0 {
		return 0
	}
	res := time.Nanosecond
	if id == clockRealtimeCoarse || id == clockMonotonicCoarse {
		res = time.Millisecond
	}
	return m.writeTimespec(addr, res)
}

// gettimeofday serves syscall 169: gettimeofday(tv, tz). Either
// pointer may be null. The timezone struct is obsolete; the kernel
// still fills it when asked, and rish reports UTC with no DST, the
// host zone the guest time above is built from.
func (m *Machine) gettimeofday(tv, tz uint64) uint64 {
	if tv != 0 {
		now := time.Now()
		if err := m.Mem.WriteUint64(tv, uint64(now.Unix())); err != nil {
			return efault
		}
		usec := uint64(now.Nanosecond() / 1000)
		if err := m.Mem.WriteUint64(tv+8, usec); err != nil {
			return efault
		}
	}
	if tz != 0 {
		if err := m.Mem.WriteUint32(tz, 0); err != nil {
			return efault
		}
		if err := m.Mem.WriteUint32(tz+4, 0); err != nil {
			return efault
		}
	}
	return 0
}

// nanosleep serves syscall 101: nanosleep(req, rem), the relative
// sleep on CLOCK_MONOTONIC that musl's nanosleep() (and with it
// BusyBox sleep and usleep) calls directly.
func (m *Machine) nanosleep(reqAddr, remAddr uint64) uint64 {
	return m.clockNanosleep(clockMonotonic, 0, reqAddr, remAddr)
}

// clockNanosleep serves syscall 115: clock_nanosleep(clockid,
// flags, req, rem). Unlike ppoll, this wait can be honoured: the
// passage of time needs no other process, so the host sleeps for
// the requested duration. Signals are delivered synchronously in
// rish, never during a sleep, so the sleep always completes and
// rem, when given, is cleared rather than filled with a remainder.
func (m *Machine) clockNanosleep(id, flags, reqAddr, remAddr uint64) uint64 {
	const timerAbstime = 1
	now, ok := clockNow(id)
	if !ok {
		return einval
	}
	sec, nsec, ok := m.readTimespec(reqAddr)
	if !ok {
		return efault
	}
	if sec < 0 || nsec < 0 || nsec >= int64(time.Second) {
		return einval
	}
	req := time.Duration(sec)*time.Second + time.Duration(nsec)
	var wait time.Duration
	if flags&timerAbstime != 0 {
		wait = req - now
	} else {
		wait = req
	}
	if wait > 0 {
		time.Sleep(wait)
	}
	if remAddr != 0 {
		if ret := m.writeTimespec(remAddr, 0); ret != 0 {
			return ret
		}
	}
	return 0
}
