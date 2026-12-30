package machine

import (
	"encoding/binary"
	"testing"
)

func TestAffinitySyscallNumbers(t *testing.T) {
	if SysSchedSetaffinity != 122 {
		t.Errorf("sched_setaffinity = %d, want 122", SysSchedSetaffinity)
	}
	if SysSchedGetaffinity != 123 {
		t.Errorf("sched_getaffinity = %d, want 123", SysSchedGetaffinity)
	}
}

func TestGetaffinityReportsCPU0(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const bufAddr = 0x8000
	// Fill the buffer with a marker: only the cpumask word may be
	// overwritten, as on a host kernel.
	for i := 0; i < 16; i++ {
		if err := m.Mem.WriteUint8(bufAddr+uint64(i), 0xAA); err != nil {
			t.Fatal(err)
		}
	}
	ret := m.syscallForTest(SysSchedGetaffinity, 0, 128, bufAddr, 0)
	if ret != cpumaskSize {
		t.Fatalf("getaffinity ret = %d, want %d (bytes copied)", ret, cpumaskSize)
	}
	v, err := m.Mem.ReadUint64(bufAddr)
	if err != nil {
		t.Fatal(err)
	}
	if v != 1 {
		t.Fatalf("mask = %#x, want CPU 0 only (1)", v)
	}
	b, err := m.Mem.ReadUint8(bufAddr + cpumaskSize)
	if err != nil {
		t.Fatal(err)
	}
	if b != 0xAA {
		t.Fatalf("byte past cpumask = %#x, want untouched 0xaa", b)
	}
	// The caller's own pid works too.
	if ret := m.syscallForTest(SysSchedGetaffinity, 1, 128, bufAddr, 0); ret != cpumaskSize {
		t.Fatalf("getaffinity(1) ret = %d, want %d", ret, cpumaskSize)
	}
}

func TestGetaffinityErrors(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const bufAddr = 0x8000
	if ret := m.syscallForTest(SysSchedGetaffinity, 999, 128, bufAddr, 0); ret != esrch {
		t.Fatalf("getaffinity(999) = %d, want ESRCH", int64(ret))
	}
	if ret := m.syscallForTest(SysSchedGetaffinity, 0, cpumaskSize-1, bufAddr, 0); ret != einval {
		t.Fatalf("getaffinity size %d = %d, want EINVAL", cpumaskSize-1, int64(ret))
	}
	if ret := m.syscallForTest(SysSchedGetaffinity, 0, 128, 0xFFFFF000, 0); ret != efault {
		t.Fatalf("getaffinity bad ptr = %d, want EFAULT", int64(ret))
	}
}

func TestSetaffinityRoundTripAndErrors(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const bufAddr = 0x8000
	write := func(v uint64) {
		var b [8]byte
		binary.LittleEndian.PutUint64(b[:], v)
		if err := m.Mem.WriteBytes(bufAddr, b[:]); err != nil {
			t.Fatal(err)
		}
	}
	// CPU 0: accepted, and getaffinity still reports just CPU 0.
	write(1)
	if ret := m.syscallForTest(SysSchedSetaffinity, 0, 128, bufAddr, 0); ret != 0 {
		t.Fatalf("setaffinity cpu0 = %d, want 0", int64(ret))
	}
	// CPU 0 plus a CPU the guest does not have: the usable part
	// takes effect, as the kernel intersects with possible CPUs.
	write(1 | 1<<40)
	if ret := m.syscallForTest(SysSchedSetaffinity, 0, 128, bufAddr, 0); ret != 0 {
		t.Fatalf("setaffinity cpu0+cpu40 = %d, want 0", int64(ret))
	}
	if ret := m.syscallForTest(SysSchedGetaffinity, 0, 128, bufAddr, 0); ret != cpumaskSize {
		t.Fatalf("getaffinity ret = %d, want %d", ret, cpumaskSize)
	}
	if v, _ := m.Mem.ReadUint64(bufAddr); v != 1 {
		t.Fatalf("mask after set = %#x, want 1", v)
	}
	// Empty mask: EINVAL.
	write(0)
	if ret := m.syscallForTest(SysSchedSetaffinity, 0, 128, bufAddr, 0); ret != einval {
		t.Fatalf("setaffinity empty = %d, want EINVAL", int64(ret))
	}
	// Only a nonexistent CPU: EINVAL.
	write(1 << 40)
	if ret := m.syscallForTest(SysSchedSetaffinity, 0, 128, bufAddr, 0); ret != einval {
		t.Fatalf("setaffinity cpu40 only = %d, want EINVAL", int64(ret))
	}
	// Zero cpusetsize and a bad pid / pointer.
	write(1)
	if ret := m.syscallForTest(SysSchedSetaffinity, 0, 0, bufAddr, 0); ret != einval {
		t.Fatalf("setaffinity size 0 = %d, want EINVAL", int64(ret))
	}
	if ret := m.syscallForTest(SysSchedSetaffinity, 999, 128, bufAddr, 0); ret != esrch {
		t.Fatalf("setaffinity(999) = %d, want ESRCH", int64(ret))
	}
	if ret := m.syscallForTest(SysSchedSetaffinity, 0, 128, 0xFFFFF000, 0); ret != efault {
		t.Fatalf("setaffinity bad ptr = %d, want EFAULT", int64(ret))
	}
	// A short buffer reads as zero past its end: two bytes naming
	// CPU 0 are enough.
	if err := m.Mem.WriteUint8(bufAddr, 1); err != nil {
		t.Fatal(err)
	}
	if err := m.Mem.WriteUint8(bufAddr+1, 0); err != nil {
		t.Fatal(err)
	}
	if ret := m.syscallForTest(SysSchedSetaffinity, 0, 2, bufAddr, 0); ret != 0 {
		t.Fatalf("setaffinity size 2 = %d, want 0", int64(ret))
	}
}
