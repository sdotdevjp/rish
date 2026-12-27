package machine

import (
	"bytes"
	"testing"
)

func TestGetrandomFillsBuffer(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const addr = 0x3000
	if ret := m.getrandom(addr, 32, 0); ret != 32 {
		t.Fatalf("getrandom(32) = %d, want 32", ret)
	}
	got := make([]byte, 32)
	if err := m.Mem.ReadBytes(addr, got); err != nil {
		t.Fatal(err)
	}
	// The bytes must not be the zeroes fresh guest memory starts
	// with (a 2^-256 chance of a false failure).
	if bytes.Equal(got, make([]byte, 32)) {
		t.Errorf("getrandom left the buffer all zero")
	}
	// A second call returns different bytes (a 2^-256 chance of
	// a false failure here too).
	if ret := m.getrandom(addr+64, 32, 0); ret != 32 {
		t.Fatalf("second getrandom(32) = %d, want 32", ret)
	}
	got2 := make([]byte, 32)
	if err := m.Mem.ReadBytes(addr+64, got2); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(got, got2) {
		t.Errorf("two getrandom calls returned identical bytes")
	}
}

func TestGetrandomFlags(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const addr = 0x3000
	// Every documented flag on its own, and NONBLOCK combined
	// with either pool flag, succeeds.
	for _, flags := range []uint64{0, grndNonblock, grndRandom,
		grndInsecure, grndNonblock | grndRandom,
		grndNonblock | grndInsecure} {
		if ret := m.getrandom(addr, 4, flags); ret != 4 {
			t.Errorf("getrandom(flags=%#x) = %#x, want 4", flags, ret)
		}
	}
	// GRND_RANDOM|GRND_INSECURE is EINVAL, as is any unknown bit.
	for _, flags := range []uint64{grndRandom | grndInsecure,
		grndAll, 0x8, 0x8000, ^uint64(0)} {
		if ret := m.getrandom(addr, 4, flags); ret != einval {
			t.Errorf("getrandom(flags=%#x) = %#x, want EINVAL (%#x)",
				flags, ret, einval)
		}
	}
}

func TestGetrandomLengthAndPointer(t *testing.T) {
	m := New(0x10000, CodeAddr)
	// A zero length is success and touches no memory, even at an
	// address outside guest memory.
	if ret := m.getrandom(0xdead0000, 0, 0); ret != 0 {
		t.Errorf("getrandom(len 0) = %#x, want 0", ret)
	}
	// But the flags are validated first, as the kernel does.
	if ret := m.getrandom(0xdead0000, 0, 0x8); ret != einval {
		t.Errorf("getrandom(len 0, bad flags) = %#x, want EINVAL (%#x)",
			ret, einval)
	}
	// A buffer outside guest memory, one running past the end,
	// and one whose end wraps are all EFAULT.
	if ret := m.getrandom(0xdead0000, 16, 0); ret != efault {
		t.Errorf("getrandom(bad pointer) = %#x, want EFAULT (%#x)", ret, efault)
	}
	if ret := m.getrandom(0x10000-8, 16, 0); ret != efault {
		t.Errorf("getrandom(past end) = %#x, want EFAULT (%#x)", ret, efault)
	}
	if ret := m.getrandom(^uint64(0)-4, 16, 0); ret != efault {
		t.Errorf("getrandom(wrapping) = %#x, want EFAULT (%#x)", ret, efault)
	}
	// A buffer ending exactly at the top of memory succeeds.
	if ret := m.getrandom(0x10000-16, 16, 0); ret != 16 {
		t.Errorf("getrandom(at end) = %#x, want 16", ret)
	}
}
