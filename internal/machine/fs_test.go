package machine

import (
	"os"
	"path/filepath"
	"testing"
	"time"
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

// dirEntForTest is one parsed struct linux_dirent64 record.
type dirEntForTest struct {
	off    uint64
	reclen uint16
	typ    byte
	name   string
}

func parseDirents(t *testing.T, m *Machine, addr, n uint64) []dirEntForTest {
	t.Helper()
	buf := make([]byte, n)
	if err := m.Mem.ReadBytes(addr, buf); err != nil {
		t.Fatal(err)
	}
	var out []dirEntForTest
	for len(buf) > 0 {
		reclen := uint16(buf[16]) | uint16(buf[17])<<8
		if reclen < 24 || int(reclen) > len(buf) {
			t.Fatalf("bad d_reclen %d in %d remaining bytes", reclen, len(buf))
		}
		rec := buf[:reclen]
		name := rec[19:]
		end := 0
		for end < len(name) && name[end] != 0 {
			end++
		}
		out = append(out, dirEntForTest{
			off:    uint64(rec[8]) | uint64(rec[9])<<8 | uint64(rec[10])<<16 | uint64(rec[11])<<24 | uint64(rec[12])<<32 | uint64(rec[13])<<40 | uint64(rec[14])<<48 | uint64(rec[15])<<56,
			reclen: reclen,
			typ:    rec[18],
			name:   string(name[:end]),
		})
		buf = buf[reclen:]
	}
	return out
}

func TestGetdents64ListsDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := New(0x10000, CodeAddr)
	putPath(t, m, dir)
	fd := m.syscallForTest(SysOpenat, atFDCWD, pathAddr, 0|oDirectory, 0)
	if fd != 3 {
		t.Fatalf("openat dir = %d, want fd 3", fd)
	}
	n := m.syscallForTest(SysGetdents64, fd, bufAddr, 4096, 0)
	if int64(n) < 0 {
		t.Fatalf("getdents64 = %d, want byte count", int64(n))
	}
	ents := parseDirents(t, m, bufAddr, n)
	if len(ents) != 4 {
		t.Fatalf("got %d entries, want 4 (., .., b.txt, sub)", len(ents))
	}
	byName := map[string]dirEntForTest{}
	for i, e := range ents {
		byName[e.name] = e
		if e.off != uint64(i+1) {
			t.Errorf("entry %q d_off = %d, want %d (next index)", e.name, e.off, i+1)
		}
		if e.reclen%8 != 0 {
			t.Errorf("entry %q d_reclen = %d, want multiple of 8", e.name, e.reclen)
		}
	}
	if e := byName["."]; e.typ != dtDir {
		t.Errorf(". d_type = %d, want DT_DIR (%d)", e.typ, dtDir)
	}
	if e := byName[".."]; e.typ != dtDir {
		t.Errorf(".. d_type = %d, want DT_DIR (%d)", e.typ, dtDir)
	}
	if e := byName["b.txt"]; e.typ != dtReg {
		t.Errorf("b.txt d_type = %d, want DT_REG (%d)", e.typ, dtReg)
	}
	if e := byName["sub"]; e.typ != dtDir {
		t.Errorf("sub d_type = %d, want DT_DIR (%d)", e.typ, dtDir)
	}
	// End of directory, then a rewind through lseek lists it again.
	if n := m.syscallForTest(SysGetdents64, fd, bufAddr, 4096, 0); n != 0 {
		t.Errorf("getdents64 at end = %d, want 0", n)
	}
	if pos := m.syscallForTest(SysLseek, fd, 0, 0, 0); pos != 0 {
		t.Fatalf("lseek rewind = %d, want 0", pos)
	}
	if n := m.syscallForTest(SysGetdents64, fd, bufAddr, 4096, 0); n == 0 {
		t.Error("getdents64 after rewind = 0, want entries again")
	}
}

func TestGetdents64SmallBufferAndErrors(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "only.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(0x10000, CodeAddr)
	putPath(t, m, dir)
	fd := m.syscallForTest(SysOpenat, atFDCWD, pathAddr, 0|oDirectory, 0)
	if fd != 3 {
		t.Fatalf("openat dir = %d, want fd 3", fd)
	}
	// A 32-byte buffer holds exactly one record at a time ("."
	// and ".." take 24 bytes, "only.txt" takes 32): 3 entries,
	// then EOF.
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		n := m.syscallForTest(SysGetdents64, fd, bufAddr, 32, 0)
		if int64(n) < 0 {
			t.Fatalf("getdents64 step %d = %d, want a record", i, int64(n))
		}
		ents := parseDirents(t, m, bufAddr, n)
		if len(ents) != 1 {
			t.Fatalf("step %d parsed %d entries, want 1", i, len(ents))
		}
		seen[ents[0].name] = true
	}
	for _, want := range []string{".", "..", "only.txt"} {
		if !seen[want] {
			t.Errorf("never saw entry %q", want)
		}
	}
	if n := m.syscallForTest(SysGetdents64, fd, bufAddr, 32, 0); n != 0 {
		t.Errorf("getdents64 at end = %d, want 0", n)
	}
	// After a rewind, a buffer too small for even "." is EINVAL.
	if pos := m.syscallForTest(SysLseek, fd, 0, 0, 0); pos != 0 {
		t.Fatalf("lseek rewind = %d, want 0", pos)
	}
	if ret := m.syscallForTest(SysGetdents64, fd, bufAddr, 16, 0); ret != einval {
		t.Errorf("getdents64 tiny buffer = %d, want -EINVAL", int64(ret))
	}
	// A regular file is ENOTDIR; a bad descriptor is EBADF.
	filePath := filepath.Join(dir, "only.txt")
	putPath(t, m, filePath)
	ffd := m.syscallForTest(SysOpenat, atFDCWD, pathAddr, 0, 0)
	if ret := m.syscallForTest(SysGetdents64, ffd, bufAddr, 4096, 0); ret != enotdir {
		t.Errorf("getdents64 on file = %d, want -ENOTDIR", int64(ret))
	}
	if ret := m.syscallForTest(SysGetdents64, 42, bufAddr, 4096, 0); ret != ebadf {
		t.Errorf("getdents64 bad fd = %d, want -EBADF", int64(ret))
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
func statField64(t *testing.T, m *Machine, off uint64) uint64 {
	t.Helper()
	v, err := m.Mem.ReadUint64(statAddr + off)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func statField32(t *testing.T, m *Machine, off uint64) uint32 {
	t.Helper()
	v, err := m.Mem.ReadUint32(statAddr + off)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// Two different files must report different, host-true st_ino and
// st_dev values; a hard link must report the same inode as its
// target with st_nlink counting both names, and st_atime must be
// the file's access time rather than a copy of its mtime.
func TestStatReportsHostIdentity(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, "b.txt")
	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(dir, "a-link.txt")
	if err := os.Link(a, link); err != nil {
		t.Fatal(err)
	}
	// Give a an atime far from its mtime.
	atime := time.Unix(1000000000, 123)
	mtime := time.Unix(1500000000, 456)
	if err := os.Chtimes(a, atime, mtime); err != nil {
		t.Fatal(err)
	}
	hostInfo, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	ex, ok := hostStat(hostInfo)
	if !ok {
		t.Skip("host stat structure unavailable")
	}

	m := New(0x10000, CodeAddr)
	statPath := func(path string) {
		t.Helper()
		putPath(t, m, path)
		if ret := m.syscallForTest(SysNewfstatat, atFDCWD, pathAddr, statAddr, 0); ret != 0 {
			t.Fatalf("newfstatat %s = %d, want 0", path, int64(ret))
		}
	}
	statPath(a)
	if got := statField64(t, m, 0); got != ex.dev {
		t.Errorf("st_dev = %d, want host %d", got, ex.dev)
	}
	if got := statField64(t, m, 8); got != ex.ino {
		t.Errorf("st_ino = %d, want host %d", got, ex.ino)
	}
	if got := statField64(t, m, 32); got != ex.rdev {
		t.Errorf("st_rdev = %d, want host %d", got, ex.rdev)
	}
	if got := statField32(t, m, 20); got != 2 {
		t.Errorf("st_nlink = %d, want 2 (hard link)", got)
	}
	if got := statField64(t, m, 72); got != uint64(atime.Unix()) {
		t.Errorf("st_atime = %d, want %d", got, atime.Unix())
	}
	if got := statField64(t, m, 80); got != uint64(atime.Nanosecond()) {
		t.Errorf("st_atime nsec = %d, want %d", got, atime.Nanosecond())
	}
	if got := statField64(t, m, 88); got != uint64(mtime.Unix()) {
		t.Errorf("st_mtime = %d, want %d", got, mtime.Unix())
	}
	if got := statField64(t, m, 104); got != uint64(ex.ctime.Unix()) {
		t.Errorf("st_ctime = %d, want host %d", got, ex.ctime.Unix())
	}
	inoA := statField64(t, m, 8)
	statPath(link)
	if got := statField64(t, m, 8); got != inoA {
		t.Errorf("hard link st_ino = %d, want same as target %d", got, inoA)
	}
	statPath(b)
	if got := statField64(t, m, 8); got == inoA {
		t.Errorf("different file reports same st_ino %d", got)
	}
	if got := statField32(t, m, 20); got != 1 {
		t.Errorf("unlinked file st_nlink = %d, want 1", got)
	}
}

// A device file's number belongs in st_rdev: stat of /dev/null
// must carry the host's rdev, which is nonzero.
func TestStatDeviceRdev(t *testing.T) {
	info, err := os.Stat("/dev/null")
	if err != nil {
		t.Skip("/dev/null unavailable")
	}
	ex, ok := hostStat(info)
	if !ok || ex.rdev == 0 {
		t.Skip("host reports no rdev for /dev/null")
	}
	m := New(0x10000, CodeAddr)
	putPath(t, m, "/dev/null")
	if ret := m.syscallForTest(SysNewfstatat, atFDCWD, pathAddr, statAddr, 0); ret != 0 {
		t.Fatalf("newfstatat /dev/null = %d, want 0", int64(ret))
	}
	if got := statField64(t, m, 32); got != ex.rdev {
		t.Errorf("st_rdev = %d, want host %d", got, ex.rdev)
	}
	if mode := statField32(t, m, 16); mode&0o170000 != 0o020000 {
		t.Errorf("st_mode = %#o, want S_IFCHR", mode)
	}
}
