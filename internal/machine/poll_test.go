package machine

import (
	"testing"
)

// setPollfds writes struct pollfd entries ({fd, events}) at addr.
func setPollfds(t *testing.T, m *Machine, addr uint64, fds ...[2]int16) {
	t.Helper()
	for i, fe := range fds {
		a := addr + uint64(i*8)
		if err := m.Mem.WriteUint32(a, uint32(int32(fe[0]))); err != nil {
			t.Fatal(err)
		}
		if err := m.Mem.WriteUint16(a+4, uint16(fe[1])); err != nil {
			t.Fatal(err)
		}
		if err := m.Mem.WriteUint16(a+6, 0xffff); err != nil { // poison: ppoll must overwrite
			t.Fatal(err)
		}
	}
}

// revents reads back the revents field of entry i.
func revents(t *testing.T, m *Machine, addr uint64, i int) uint16 {
	t.Helper()
	v, err := m.Mem.ReadUint16(addr + uint64(i*8) + 6)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestPpollStdinAndOutputAlwaysReady(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const addr = 0x3000
	// fd 0 with no stdin bytes is at EOF: a read returns at once,
	// so POLLIN is reported. fd 1 is writable. fd 2 polled for
	// POLLIN only reports nothing.
	setPollfds(t, m, addr, [2]int16{0, pollIn}, [2]int16{1, pollOut}, [2]int16{2, pollIn})
	if n := m.ppoll(addr, 3, 0); n != 2 {
		t.Fatalf("ppoll = %d, want 2", n)
	}
	if got := revents(t, m, addr, 0); got != pollIn {
		t.Errorf("stdin revents = %#x, want POLLIN", got)
	}
	if got := revents(t, m, addr, 1); got != pollOut {
		t.Errorf("stdout revents = %#x, want POLLOUT", got)
	}
	if got := revents(t, m, addr, 2); got != 0 {
		t.Errorf("stderr revents = %#x, want 0", got)
	}
}

func TestPpollBadAndNegativeFds(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const addr = 0x3000
	setPollfds(t, m, addr, [2]int16{42, pollIn}, [2]int16{-1, pollIn})
	if n := m.ppoll(addr, 2, 0); n != 1 {
		t.Fatalf("ppoll = %d, want 1 (only the bad fd counts)", n)
	}
	if got := revents(t, m, addr, 0); got != pollNval {
		t.Errorf("bad fd revents = %#x, want POLLNVAL", got)
	}
	if got := revents(t, m, addr, 1); got != 0 {
		t.Errorf("negative fd revents = %#x, want 0 (ignored)", got)
	}
}

func TestPpollPipeReadiness(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const (
		fdsAddr  = 0x3000
		pollAddr = 0x3800
		dataAddr = 0x4000
	)
	if ret := m.pipe2(fdsAddr, 0); ret != 0 {
		t.Fatalf("pipe2 = %#x, want 0", ret)
	}
	raw, err := m.Mem.ReadUint64(fdsAddr)
	if err != nil {
		t.Fatal(err)
	}
	rfd := int16(uint32(raw))
	wfd := int16(uint32(raw >> 32))

	// Empty pipe, writer open: nothing ready, and ppoll returns 0
	// instead of blocking even with a null (infinite) timeout.
	setPollfds(t, m, pollAddr, [2]int16{rfd, pollIn})
	if n := m.ppoll(pollAddr, 1, 0); n != 0 {
		t.Fatalf("ppoll on empty pipe = %d, want 0", n)
	}
	// The write end is writable.
	setPollfds(t, m, pollAddr, [2]int16{wfd, pollOut})
	if n := m.ppoll(pollAddr, 1, 0); n != 1 {
		t.Fatalf("ppoll on write end = %d, want 1", n)
	}

	// Data in the pipe makes the read end readable.
	if err := m.Mem.WriteBytes(dataAddr, []byte("xy")); err != nil {
		t.Fatal(err)
	}
	if n := m.writeFd(uint64(wfd), dataAddr, 2); n != 2 {
		t.Fatalf("write = %d, want 2", n)
	}
	setPollfds(t, m, pollAddr, [2]int16{rfd, pollIn})
	if n := m.ppoll(pollAddr, 1, 0); n != 1 {
		t.Fatalf("ppoll on filled pipe = %d, want 1", n)
	}
	if got := revents(t, m, pollAddr, 0); got != pollIn {
		t.Errorf("read end revents = %#x, want POLLIN", got)
	}

	// Writer closed with data left: POLLIN and POLLHUP together.
	// POLLHUP is reported even when not requested.
	if ret := m.closeFd(uint64(wfd)); ret != 0 {
		t.Fatalf("close write end = %#x, want 0", ret)
	}
	setPollfds(t, m, pollAddr, [2]int16{rfd, 0})
	if n := m.ppoll(pollAddr, 1, 0); n != 1 {
		t.Fatalf("ppoll on hung-up pipe = %d, want 1", n)
	}
	if got := revents(t, m, pollAddr, 0); got != pollHup {
		t.Errorf("read end revents = %#x, want POLLHUP only (POLLIN not requested)", got)
	}
	setPollfds(t, m, pollAddr, [2]int16{rfd, pollIn})
	m.ppoll(pollAddr, 1, 0)
	if got := revents(t, m, pollAddr, 0); got != pollIn|pollHup {
		t.Errorf("read end revents = %#x, want POLLIN|POLLHUP", got)
	}
}

func TestPpollPipeWriteEndNoReaders(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const fdsAddr = 0x3000
	if ret := m.pipe2(fdsAddr, 0); ret != 0 {
		t.Fatalf("pipe2 = %#x, want 0", ret)
	}
	raw, err := m.Mem.ReadUint64(fdsAddr)
	if err != nil {
		t.Fatal(err)
	}
	rfd := uint64(uint32(raw))
	wfd := int16(uint32(raw >> 32))
	if ret := m.closeFd(rfd); ret != 0 {
		t.Fatalf("close read end = %#x, want 0", ret)
	}
	setPollfds(t, m, 0x3800, [2]int16{wfd, pollOut})
	if n := m.ppoll(0x3800, 1, 0); n != 1 {
		t.Fatalf("ppoll = %d, want 1", n)
	}
	if got := revents(t, m, 0x3800, 0); got != pollErr|pollOut {
		t.Errorf("write end revents = %#x, want POLLERR|POLLOUT", got)
	}
}

func TestPpollRegularFileReady(t *testing.T) {
	m := New(0x10000, CodeAddr)
	path := t.TempDir() + "/f.txt"
	const (
		pathAddr = 0x3000
		pollAddr = 0x3800
	)
	if err := m.Mem.WriteBytes(pathAddr, append([]byte(path), 0)); err != nil {
		t.Fatal(err)
	}
	fd := m.openat(atFDCWD, pathAddr, oCreat|2 /* O_RDWR */, 0o644)
	if fd >= 1<<63 {
		t.Fatalf("openat = %#x, want a descriptor", fd)
	}
	setPollfds(t, m, pollAddr, [2]int16{int16(fd), pollIn | pollOut})
	if n := m.ppoll(pollAddr, 1, 0); n != 1 {
		t.Fatalf("ppoll = %d, want 1", n)
	}
	if got := revents(t, m, pollAddr, 0); got != pollIn|pollOut {
		t.Errorf("file revents = %#x, want POLLIN|POLLOUT", got)
	}
}

func TestPpollBadTimeoutPointer(t *testing.T) {
	m := New(0x10000, CodeAddr)
	if got := m.ppoll(0x3000, 0, 0xdead0000); got != efault {
		t.Errorf("ppoll with bad timeout = %#x, want EFAULT (%#x)", got, efault)
	}
	// nfds == 0 with a null timeout is a pure (here, immediate) wait.
	if got := m.ppoll(0, 0, 0); got != 0 {
		t.Errorf("ppoll with no fds = %d, want 0", got)
	}
}
