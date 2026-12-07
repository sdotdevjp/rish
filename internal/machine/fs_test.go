package machine

import (
	"os"
	"path/filepath"
	"testing"
)

// syscall drives handleSyscall with the given a7 and arguments and
// returns the guest's a0 afterwards.
func (m *Machine) syscallForTest(n, a0, a1, a2, a3 uint64) uint64 {
	m.CPU.SetReg(17, n)
	m.CPU.SetReg(10, a0)
	m.CPU.SetReg(11, a1)
	m.CPU.SetReg(12, a2)
	m.CPU.SetReg(13, a3)
	m.handleSyscall()
	return m.CPU.Reg(10)
}

const (
	pathAddr = 0x3000
	bufAddr  = 0x4000
	statAddr = 0x5000
	iovAddr  = 0x6000
)

func putPath(t *testing.T, m *Machine, path string) {
	t.Helper()
	if err := m.Mem.WriteBytes(pathAddr, append([]byte(path), 0)); err != nil {
		t.Fatal(err)
	}
}

func TestOpenatReadFstatLseekClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.txt")
	content := []byte("hello filesystem world\n")
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(0x10000, CodeAddr)
	putPath(t, m, path)

	fd := m.syscallForTest(SysOpenat, atFDCWD, pathAddr, 0, 0) // O_RDONLY
	if fd != 3 {
		t.Fatalf("openat = %d, want fd 3", fd)
	}
	// fstat: st_mode is a regular file, st_size matches.
	if ret := m.syscallForTest(SysFstat, fd, statAddr, 0, 0); ret != 0 {
		t.Fatalf("fstat = %d, want 0", int64(ret))
	}
	mode, err := m.Mem.ReadUint32(statAddr + 16)
	if err != nil {
		t.Fatal(err)
	}
	if mode&0o170000 != 0o100000 {
		t.Errorf("st_mode = %#o, want S_IFREG", mode)
	}
	size, err := m.Mem.ReadUint64(statAddr + 48)
	if err != nil {
		t.Fatal(err)
	}
	if size != uint64(len(content)) {
		t.Errorf("st_size = %d, want %d", size, len(content))
	}
	// read the whole file.
	n := m.syscallForTest(SysRead, fd, bufAddr, 4096, 0)
	if n != uint64(len(content)) {
		t.Fatalf("read = %d, want %d", n, len(content))
	}
	got := make([]byte, n)
	if err := m.Mem.ReadBytes(bufAddr, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != string(content) {
		t.Errorf("read bytes = %q, want %q", got, content)
	}
	// EOF, then lseek back to offset 6 and read again.
	if n := m.syscallForTest(SysRead, fd, bufAddr, 4096, 0); n != 0 {
		t.Errorf("read at EOF = %d, want 0", n)
	}
	if pos := m.syscallForTest(SysLseek, fd, 6, 0, 0); pos != 6 { // SEEK_SET
		t.Fatalf("lseek = %d, want 6", pos)
	}
	n = m.syscallForTest(SysRead, fd, bufAddr, 5, 0)
	got = make([]byte, n)
	if err := m.Mem.ReadBytes(bufAddr, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != "files" {
		t.Errorf("read after lseek = %q, want %q", got, "files")
	}
	// close, then reads fail with EBADF.
	if ret := m.syscallForTest(SysClose, fd, 0, 0, 0); ret != 0 {
		t.Fatalf("close = %d, want 0", int64(ret))
	}
	if ret := m.syscallForTest(SysRead, fd, bufAddr, 1, 0); ret != ebadf {
		t.Errorf("read after close = %d, want -EBADF", int64(ret))
	}
}

func TestOpenatNonexistentReturnsENOENT(t *testing.T) {
	m := New(0x10000, CodeAddr)
	putPath(t, m, filepath.Join(t.TempDir(), "nope.txt"))
	if ret := m.syscallForTest(SysOpenat, atFDCWD, pathAddr, 0, 0); ret != enoent {
		t.Errorf("openat = %d, want -ENOENT", int64(ret))
	}
}

func TestOpenatCreateWriteAndReadBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.txt")
	m := New(0x10000, CodeAddr)
	putPath(t, m, path)
	if err := m.Mem.WriteBytes(bufAddr, []byte("written by guest")); err != nil {
		t.Fatal(err)
	}
	fd := m.syscallForTest(SysOpenat, atFDCWD, pathAddr, 1|oCreat|oTrunc, 0o644) // O_WRONLY
	if fd != 3 {
		t.Fatalf("openat = %d, want fd 3", fd)
	}
	if n := m.syscallForTest(SysWrite, fd, bufAddr, 16, 0); n != 16 {
		t.Fatalf("write = %d, want 16", n)
	}
	if ret := m.syscallForTest(SysClose, fd, 0, 0, 0); ret != 0 {
		t.Fatalf("close = %d, want 0", int64(ret))
	}
	host, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(host) != "written by guest" {
		t.Errorf("host file = %q, want %q", host, "written by guest")
	}
	// newfstatat by path sees the same size.
	if ret := m.syscallForTest(SysNewfstatat, atFDCWD, pathAddr, statAddr, 0); ret != 0 {
		t.Fatalf("newfstatat = %d, want 0", int64(ret))
	}
	size, err := m.Mem.ReadUint64(statAddr + 48)
	if err != nil {
		t.Fatal(err)
	}
	if size != 16 {
		t.Errorf("st_size = %d, want 16", size)
	}
}

func TestReadvScattersAcrossIovecs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.txt")
	if err := os.WriteFile(path, []byte("abcdef"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(0x10000, CodeAddr)
	putPath(t, m, path)
	fd := m.syscallForTest(SysOpenat, atFDCWD, pathAddr, 0, 0)
	if fd != 3 {
		t.Fatalf("openat = %d, want fd 3", fd)
	}
	// Two iovecs: {bufAddr, 2} and {bufAddr+16, 4}.
	for i, kv := range [][2]uint64{{bufAddr, 2}, {bufAddr + 16, 4}} {
		if err := m.Mem.WriteUint64(iovAddr+uint64(i*16), kv[0]); err != nil {
			t.Fatal(err)
		}
		if err := m.Mem.WriteUint64(iovAddr+uint64(i*16+8), kv[1]); err != nil {
			t.Fatal(err)
		}
	}
	if n := m.syscallForTest(SysReadv, fd, iovAddr, 2, 0); n != 6 {
		t.Fatalf("readv = %d, want 6", n)
	}
	a := make([]byte, 2)
	b := make([]byte, 4)
	if err := m.Mem.ReadBytes(bufAddr, a); err != nil {
		t.Fatal(err)
	}
	if err := m.Mem.ReadBytes(bufAddr+16, b); err != nil {
		t.Fatal(err)
	}
	if string(a) != "ab" || string(b) != "cdef" {
		t.Errorf("readv got %q + %q, want %q + %q", a, b, "ab", "cdef")
	}
}

// BusyBox gzip opens its input file, then dup3's it onto stdin and
// reads fd 0. The dup must share the file offset, and closing the
// original descriptor must not close the file.
func TestDup3FileOntoStdin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.txt")
	if err := os.WriteFile(path, []byte("dup3 target"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(0x10000, CodeAddr)
	m.Stdin = []byte("real stdin")
	putPath(t, m, path)
	fd := m.syscallForTest(SysOpenat, atFDCWD, pathAddr, 0, 0)
	if fd != 3 {
		t.Fatalf("openat = %d, want fd 3", fd)
	}
	if ret := m.syscallForTest(SysDup3, fd, 0, 0, 0); ret != 0 {
		t.Fatalf("dup3 = %d, want 0", int64(ret))
	}
	// Read part of the file through fd 0, close the original fd,
	// and the rest still reads through fd 0 at the shared offset.
	n := m.syscallForTest(SysRead, 0, bufAddr, 4, 0)
	if n != 4 {
		t.Fatalf("read via dup = %d, want 4", n)
	}
	if ret := m.syscallForTest(SysClose, fd, 0, 0, 0); ret != 0 {
		t.Fatalf("close = %d, want 0", int64(ret))
	}
	n = m.syscallForTest(SysRead, 0, bufAddr+4, 64, 0)
	got := make([]byte, 4+n)
	if err := m.Mem.ReadBytes(bufAddr, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != "dup3 target" {
		t.Errorf("read via dup = %q, want %q", got, "dup3 target")
	}
	// dup3 with old == new is EINVAL, and a bad old fd is EBADF.
	if ret := m.syscallForTest(SysDup3, 0, 0, 0, 0); ret != einval {
		t.Errorf("dup3 same fd = %d, want -EINVAL", int64(ret))
	}
	if ret := m.syscallForTest(SysDup3, 9, 5, 0, 0); ret != ebadf {
		t.Errorf("dup3 bad fd = %d, want -EBADF", int64(ret))
	}
}

func TestDupPicksLowestFreeFd(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.Stdin = []byte("abc")
	// Close stdin, then dup of stdout lands on fd 0.
	if ret := m.syscallForTest(SysClose, 0, 0, 0, 0); ret != 0 {
		t.Fatalf("close stdin = %d, want 0", int64(ret))
	}
	if ret := m.syscallForTest(SysDup, 1, 0, 0, 0); ret != 0 {
		t.Fatalf("dup = %d, want fd 0", int64(ret))
	}
	if err := m.Mem.WriteBytes(bufAddr, []byte("xy")); err != nil {
		t.Fatal(err)
	}
	if n := m.syscallForTest(SysWrite, 0, bufAddr, 2, 0); n != 2 {
		t.Fatalf("write via dup = %d, want 2", n)
	}
	if string(m.Output) != "xy" {
		t.Errorf("output = %q, want %q", m.Output, "xy")
	}
}

func TestUnlinkatRemovesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gone.txt")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(0x10000, CodeAddr)
	putPath(t, m, path)
	if ret := m.syscallForTest(SysUnlinkat, atFDCWD, pathAddr, 0, 0); ret != 0 {
		t.Fatalf("unlinkat = %d, want 0", int64(ret))
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("file still exists after unlinkat (err = %v)", err)
	}
	if ret := m.syscallForTest(SysUnlinkat, atFDCWD, pathAddr, 0, 0); ret != enoent {
		t.Errorf("unlinkat again = %d, want -ENOENT", int64(ret))
	}
}

func TestStdinComesFromMachineStdin(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.Stdin = []byte("piped in")
	n := m.syscallForTest(SysRead, 0, bufAddr, 4096, 0)
	if n != 8 {
		t.Fatalf("read stdin = %d, want 8", n)
	}
	got := make([]byte, n)
	if err := m.Mem.ReadBytes(bufAddr, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != "piped in" {
		t.Errorf("stdin bytes = %q, want %q", got, "piped in")
	}
	if n := m.syscallForTest(SysRead, 0, bufAddr, 4096, 0); n != 0 {
		t.Errorf("second stdin read = %d, want EOF (0)", n)
	}
}
