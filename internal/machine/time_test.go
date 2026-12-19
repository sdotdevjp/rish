package machine

import (
	"testing"
	"time"
)

// readSpec reads back the struct timespec at addr as a duration
// since its clock's epoch.
func readSpec(t *testing.T, m *Machine, addr uint64) time.Duration {
	t.Helper()
	sec, err := m.Mem.ReadUint64(addr)
	if err != nil {
		t.Fatal(err)
	}
	nsec, err := m.Mem.ReadUint64(addr + 8)
	if err != nil {
		t.Fatal(err)
	}
	return time.Duration(int64(sec))*time.Second + time.Duration(int64(nsec))
}

func TestClockGettimeRealtimeMatchesHost(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const addr = 0x3000
	before := time.Now()
	if ret := m.clockGettime(clockRealtime, addr); ret != 0 {
		t.Fatalf("clock_gettime(REALTIME) = %#x, want 0", ret)
	}
	got := readSpec(t, m, addr)
	after := time.Now()
	lo := time.Duration(before.Unix())*time.Second + time.Duration(before.Nanosecond())
	hi := time.Duration(after.Unix())*time.Second + time.Duration(after.Nanosecond())
	if got < lo || got > hi {
		t.Errorf("realtime = %v, want within [%v, %v]", got, lo, hi)
	}
}

func TestClockGettimeMonotonicNondecreasing(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const addr = 0x3000
	if ret := m.clockGettime(clockMonotonic, addr); ret != 0 {
		t.Fatalf("clock_gettime(MONOTONIC) = %#x, want 0", ret)
	}
	first := readSpec(t, m, addr)
	if first < 0 {
		t.Errorf("monotonic = %v, want >= 0", first)
	}
	if ret := m.clockGettime(clockMonotonic, addr); ret != 0 {
		t.Fatalf("clock_gettime(MONOTONIC) = %#x, want 0", ret)
	}
	if second := readSpec(t, m, addr); second < first {
		t.Errorf("monotonic went backwards: %v then %v", first, second)
	}
	// The other monotonic-family clocks answer too.
	for _, id := range []uint64{clockMonotonicRaw, clockBoottime,
		clockRealtimeCoarse, clockMonotonicCoarse,
		clockProcessCPUTimeID, clockThreadCPUTimeID} {
		if ret := m.clockGettime(id, addr); ret != 0 {
			t.Errorf("clock_gettime(%d) = %#x, want 0", id, ret)
		}
	}
}

func TestClockGettimeBadClockAndPointer(t *testing.T) {
	m := New(0x10000, CodeAddr)
	if ret := m.clockGettime(99, 0x3000); ret != einval {
		t.Errorf("clock_gettime(bad clock) = %#x, want EINVAL (%#x)", ret, einval)
	}
	if ret := m.clockGettime(clockRealtime, 0xdead0000); ret != efault {
		t.Errorf("clock_gettime(bad pointer) = %#x, want EFAULT (%#x)", ret, efault)
	}
}

func TestClockGetres(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const addr = 0x3000
	if ret := m.clockGetres(clockRealtime, addr); ret != 0 {
		t.Fatalf("clock_getres(REALTIME) = %#x, want 0", ret)
	}
	if got := readSpec(t, m, addr); got != time.Nanosecond {
		t.Errorf("realtime resolution = %v, want 1ns", got)
	}
	if ret := m.clockGetres(clockMonotonicCoarse, addr); ret != 0 {
		t.Fatalf("clock_getres(MONOTONIC_COARSE) = %#x, want 0", ret)
	}
	if got := readSpec(t, m, addr); got != time.Millisecond {
		t.Errorf("coarse resolution = %v, want 1ms", got)
	}
	// A null res pointer is success, and a bad clock is EINVAL.
	if ret := m.clockGetres(clockRealtime, 0); ret != 0 {
		t.Errorf("clock_getres(REALTIME, NULL) = %#x, want 0", ret)
	}
	if ret := m.clockGetres(99, addr); ret != einval {
		t.Errorf("clock_getres(bad clock) = %#x, want EINVAL (%#x)", ret, einval)
	}
}

func TestGettimeofdayMatchesHost(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const addr = 0x3000
	before := time.Now().Unix()
	if ret := m.gettimeofday(addr, addr+16); ret != 0 {
		t.Fatalf("gettimeofday = %#x, want 0", ret)
	}
	after := time.Now().Unix()
	sec, err := m.Mem.ReadUint64(addr)
	if err != nil {
		t.Fatal(err)
	}
	if int64(sec) < before || int64(sec) > after {
		t.Errorf("tv_sec = %d, want within [%d, %d]", sec, before, after)
	}
	usec, err := m.Mem.ReadUint64(addr + 8)
	if err != nil {
		t.Fatal(err)
	}
	if usec >= 1_000_000 {
		t.Errorf("tv_usec = %d, want < 1000000", usec)
	}
	// The timezone struct is written as UTC, no DST.
	for _, off := range []uint64{16, 20} {
		v, err := m.Mem.ReadUint32(addr + off)
		if err != nil {
			t.Fatal(err)
		}
		if v != 0 {
			t.Errorf("tz field at +%d = %d, want 0", off, v)
		}
	}
	// Null pointers are accepted.
	if ret := m.gettimeofday(0, 0); ret != 0 {
		t.Errorf("gettimeofday(NULL, NULL) = %#x, want 0", ret)
	}
	if ret := m.gettimeofday(0xdead0000, 0); ret != efault {
		t.Errorf("gettimeofday(bad pointer) = %#x, want EFAULT (%#x)", ret, efault)
	}
}

func TestClockNanosleepValidation(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const (
		reqAddr = 0x3000
		remAddr = 0x3100
	)
	write := func(sec, nsec int64) {
		if err := m.Mem.WriteUint64(reqAddr, uint64(sec)); err != nil {
			t.Fatal(err)
		}
		if err := m.Mem.WriteUint64(reqAddr+8, uint64(nsec)); err != nil {
			t.Fatal(err)
		}
	}
	// A zero relative sleep returns at once and clears rem.
	write(0, 0)
	if ret := m.clockNanosleep(clockRealtime, 0, reqAddr, remAddr); ret != 0 {
		t.Fatalf("clock_nanosleep(0) = %#x, want 0", ret)
	}
	if got := readSpec(t, m, remAddr); got != 0 {
		t.Errorf("rem = %v, want 0", got)
	}
	// An absolute time in the past returns at once too.
	write(1, 0)
	if ret := m.clockNanosleep(clockRealtime, 1 /* TIMER_ABSTIME */, reqAddr, 0); ret != 0 {
		t.Errorf("clock_nanosleep(past abstime) = %#x, want 0", ret)
	}
	// Out-of-range requests and bad clocks are EINVAL, a bad
	// request pointer is EFAULT.
	write(0, int64(time.Second))
	if ret := m.clockNanosleep(clockRealtime, 0, reqAddr, 0); ret != einval {
		t.Errorf("clock_nanosleep(nsec=1e9) = %#x, want EINVAL (%#x)", ret, einval)
	}
	write(-1, 0)
	if ret := m.clockNanosleep(clockRealtime, 0, reqAddr, 0); ret != einval {
		t.Errorf("clock_nanosleep(sec=-1) = %#x, want EINVAL (%#x)", ret, einval)
	}
	write(0, 0)
	if ret := m.clockNanosleep(99, 0, reqAddr, 0); ret != einval {
		t.Errorf("clock_nanosleep(bad clock) = %#x, want EINVAL (%#x)", ret, einval)
	}
	if ret := m.clockNanosleep(clockRealtime, 0, 0xdead0000, 0); ret != efault {
		t.Errorf("clock_nanosleep(bad pointer) = %#x, want EFAULT (%#x)", ret, efault)
	}
}

func TestClockNanosleepActuallySleeps(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const reqAddr = 0x3000
	if err := m.Mem.WriteUint64(reqAddr, 0); err != nil {
		t.Fatal(err)
	}
	if err := m.Mem.WriteUint64(reqAddr+8, uint64(20*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if ret := m.clockNanosleep(clockMonotonic, 0, reqAddr, 0); ret != 0 {
		t.Fatalf("clock_nanosleep(20ms) = %#x, want 0", ret)
	}
	if elapsed := time.Since(start); elapsed < 20*time.Millisecond {
		t.Errorf("slept %v, want at least 20ms", elapsed)
	}
}
