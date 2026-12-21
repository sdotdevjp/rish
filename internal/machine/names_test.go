package machine

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// putPathAt writes a NUL-terminated path at addr; the name syscalls
// take up to two paths, at pathAddr and path2Addr.
const path2Addr = 0x3800

func putPathAt(t *testing.T, m *Machine, addr uint64, path string) {
	t.Helper()
	if err := m.Mem.WriteBytes(addr, append([]byte(path), 0)); err != nil {
		t.Fatal(err)
	}
}

// syscall5 is syscallForTest with the fifth argument register set.
func (m *Machine) syscall5(n, a0, a1, a2, a3, a4 uint64) uint64 {
	m.CPU.SetReg(14, a4)
	return m.syscallForTest(n, a0, a1, a2, a3)
}

func TestMkdiratAndRmdirViaUnlinkat(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "newdir")
	m := New(0x10000, CodeAddr)
	putPath(t, m, dir)
	if ret := m.syscallForTest(SysMkdirat, atFDCWD, pathAddr, 0o755, 0); ret != 0 {
		t.Fatalf("mkdirat = %d, want 0", int64(ret))
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatalf("directory not created: %v", err)
	}
	// A second mkdirat is EEXIST.
	if ret := m.syscallForTest(SysMkdirat, atFDCWD, pathAddr, 0o755, 0); ret != eexist {
		t.Fatalf("mkdirat again = %d, want EEXIST", int64(ret))
	}
	// unlinkat with AT_REMOVEDIR removes it again.
	if ret := m.syscallForTest(SysUnlinkat, atFDCWD, pathAddr, 0x200, 0); ret != 0 {
		t.Fatalf("unlinkat AT_REMOVEDIR = %d, want 0", int64(ret))
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("directory still there: %v", err)
	}
}

func TestSymlinkatReadlinkatLinkat(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(target, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	m := New(0x10000, CodeAddr)

	// symlinkat(target, AT_FDCWD, linkpath): the target string is
	// stored verbatim.
	putPathAt(t, m, pathAddr, target)
	putPathAt(t, m, path2Addr, link)
	if ret := m.syscallForTest(SysSymlinkat, pathAddr, atFDCWD, path2Addr, 0); ret != 0 {
		t.Fatalf("symlinkat = %d, want 0", int64(ret))
	}
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Fatalf("host symlink = %q, %v; want %q", got, err, target)
	}

	// readlinkat returns the target length and the bytes, no NUL.
	putPath(t, m, link)
	if ret := m.syscallForTest(SysReadlinkat, atFDCWD, pathAddr, bufAddr, 4096); ret != uint64(len(target)) {
		t.Fatalf("readlinkat = %d, want %d", ret, len(target))
	}
	buf := make([]byte, len(target))
	if err := m.Mem.ReadBytes(bufAddr, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != target {
		t.Fatalf("readlinkat buf = %q, want %q", buf, target)
	}
	// A small buffer truncates silently to bufsiz.
	if ret := m.syscallForTest(SysReadlinkat, atFDCWD, pathAddr, bufAddr, 4); ret != 4 {
		t.Fatalf("readlinkat small buf = %d, want 4", ret)
	}
	// readlinkat on a regular file is EINVAL.
	putPath(t, m, target)
	if ret := m.syscallForTest(SysReadlinkat, atFDCWD, pathAddr, bufAddr, 4096); ret != einval {
		t.Fatalf("readlinkat regular = %d, want EINVAL", int64(ret))
	}

	// linkat makes a hard link: same host inode afterwards.
	hard := filepath.Join(dir, "hard")
	putPathAt(t, m, pathAddr, target)
	putPathAt(t, m, path2Addr, hard)
	if ret := m.syscall5(SysLinkat, atFDCWD, pathAddr, atFDCWD, path2Addr, 0); ret != 0 {
		t.Fatalf("linkat = %d, want 0", int64(ret))
	}
	fi1, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	fi2, err := os.Stat(hard)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(fi1, fi2) {
		t.Fatal("linkat did not create a hard link")
	}
}

func TestRenameatAndRenameat2Noreplace(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "old")
	dst := filepath.Join(dir, "new")
	if err := os.WriteFile(old, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(0x10000, CodeAddr)
	putPathAt(t, m, pathAddr, old)
	putPathAt(t, m, path2Addr, dst)
	if ret := m.syscallForTest(SysRenameat, atFDCWD, pathAddr, atFDCWD, path2Addr); ret != 0 {
		t.Fatalf("renameat = %d, want 0", int64(ret))
	}
	if _, err := os.Stat(dst); err != nil {
		t.Fatalf("renamed file missing: %v", err)
	}

	// renameat2 with RENAME_NOREPLACE onto an existing file is
	// EEXIST and leaves both files alone.
	other := filepath.Join(dir, "other")
	if err := os.WriteFile(other, []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	putPathAt(t, m, pathAddr, other)
	putPathAt(t, m, path2Addr, dst)
	if ret := m.syscall5(SysRenameat2, atFDCWD, pathAddr, atFDCWD, path2Addr, 1); ret != eexist {
		t.Fatalf("renameat2 NOREPLACE = %d, want EEXIST", int64(ret))
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("source vanished: %v", err)
	}
	// RENAME_EXCHANGE is refused with EINVAL.
	if ret := m.syscall5(SysRenameat2, atFDCWD, pathAddr, atFDCWD, path2Addr, 2); ret != einval {
		t.Fatalf("renameat2 EXCHANGE = %d, want EINVAL", int64(ret))
	}
}

func TestFchmodatFchmodAndTruncate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(0x10000, CodeAddr)
	putPath(t, m, path)
	if ret := m.syscallForTest(SysFchmodat, atFDCWD, pathAddr, 0o600, 0); ret != 0 {
		t.Fatalf("fchmodat = %d, want 0", int64(ret))
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", info.Mode().Perm())
	}
	// faccessat: the file exists and is readable, a missing one
	// is ENOENT.
	if ret := m.syscallForTest(SysFaccessat, atFDCWD, pathAddr, 0, 0); ret != 0 {
		t.Fatalf("faccessat F_OK = %d, want 0", int64(ret))
	}
	putPath(t, m, path+"-missing")
	if ret := m.syscallForTest(SysFaccessat, atFDCWD, pathAddr, 0, 0); ret != enoent {
		t.Fatalf("faccessat missing = %d, want ENOENT", int64(ret))
	}
	putPath(t, m, path)

	// truncate by path, then fchmod and ftruncate by descriptor.
	if ret := m.syscallForTest(SysTruncate, pathAddr, 4, 0, 0); ret != 0 {
		t.Fatalf("truncate = %d, want 0", int64(ret))
	}
	if info, _ := os.Stat(path); info.Size() != 4 {
		t.Fatalf("size = %d, want 4", info.Size())
	}
	fd := m.syscallForTest(SysOpenat, atFDCWD, pathAddr, 2, 0) // O_RDWR
	if int64(fd) < 0 {
		t.Fatalf("openat = %d", int64(fd))
	}
	if ret := m.syscallForTest(SysFchmod, fd, 0o640, 0, 0); ret != 0 {
		t.Fatalf("fchmod = %d, want 0", int64(ret))
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %o, want 640", info.Mode().Perm())
	}
	if ret := m.syscallForTest(SysFtruncate, fd, 2, 0, 0); ret != 0 {
		t.Fatalf("ftruncate = %d, want 0", int64(ret))
	}
	if info, _ := os.Stat(path); info.Size() != 2 {
		t.Fatalf("size = %d, want 2", info.Size())
	}
}

func TestFchmodatFollowsSymlinkAndFchmodat2(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	link := filepath.Join(dir, "link")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	m := New(0x10000, CodeAddr)

	// fchmodat has no flags argument in the kernel ABI and always
	// follows: chmodding the link chmods the target. (musl leaves
	// the fourth register unset, so the test passes garbage there
	// on purpose.)
	putPath(t, m, link)
	m.CPU.SetReg(13, 0xfffff1)
	if ret := m.syscallForTest(SysFchmodat, atFDCWD, pathAddr, 0o600, 0); ret != 0 {
		t.Fatalf("fchmodat on symlink = %d, want 0", int64(ret))
	}
	if info, _ := os.Stat(target); info.Mode().Perm() != 0o600 {
		t.Fatalf("target mode = %o, want 600", info.Mode().Perm())
	}

	// fchmodat2 with AT_SYMLINK_NOFOLLOW on a symlink is
	// EOPNOTSUPP; with flags 0 it follows like fchmodat.
	if ret := m.syscallForTest(SysFchmodat2, atFDCWD, pathAddr, 0o640, atSymlinkNoFollow); ret != eopnotsupp {
		t.Fatalf("fchmodat2 NOFOLLOW on symlink = %d, want EOPNOTSUPP", int64(ret))
	}
	if ret := m.syscallForTest(SysFchmodat2, atFDCWD, pathAddr, 0o640, 0); ret != 0 {
		t.Fatalf("fchmodat2 flags 0 = %d, want 0", int64(ret))
	}
	if info, _ := os.Stat(target); info.Mode().Perm() != 0o640 {
		t.Fatalf("target mode = %o, want 640", info.Mode().Perm())
	}
	// An unknown flag bit is EINVAL.
	if ret := m.syscallForTest(SysFchmodat2, atFDCWD, pathAddr, 0o640, 0x200); ret != einval {
		t.Fatalf("fchmodat2 bad flag = %d, want EINVAL", int64(ret))
	}
}

func TestUtimensatExplicitAndOmit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(0x10000, CodeAddr)
	putPath(t, m, path)

	// times: atime = 1000000000, mtime = UTIME_OMIT.
	const timesAddr = 0x7000
	put64 := func(off uint64, v uint64) {
		var b [8]byte
		for i := 0; i < 8; i++ {
			b[i] = byte(v >> (8 * i))
		}
		if err := m.Mem.WriteBytes(timesAddr+off, b[:]); err != nil {
			t.Fatal(err)
		}
	}
	put64(0, 1000000000)  // atime sec
	put64(8, 500)         // atime nsec
	put64(16, 0)          // mtime sec (ignored)
	put64(24, 1073741822) // mtime nsec = UTIME_OMIT
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if ret := m.syscallForTest(SysUtimensat, atFDCWD, pathAddr, timesAddr, 0); ret != 0 {
		t.Fatalf("utimensat = %d, want 0", int64(ret))
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("mtime changed to %v, want unchanged %v", after.ModTime(), before.ModTime())
	}
	if atime, _ := statAtime(after); atime.Unix() != 1000000000 {
		t.Fatalf("atime = %v, want 1000000000", atime)
	}

	// NULL times sets both to about now.
	if ret := m.syscallForTest(SysUtimensat, atFDCWD, pathAddr, 0, 0); ret != 0 {
		t.Fatalf("utimensat NULL = %d, want 0", int64(ret))
	}
	after, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(after.ModTime()) > time.Minute {
		t.Fatalf("mtime = %v, want about now", after.ModTime())
	}

	// An out-of-range tv_nsec is EINVAL.
	put64(8, 1_000_000_000)
	if ret := m.syscallForTest(SysUtimensat, atFDCWD, pathAddr, timesAddr, 0); ret != einval {
		t.Fatalf("utimensat bad nsec = %d, want EINVAL", int64(ret))
	}
}

func TestMknodatRegularFifoAndErrors(t *testing.T) {
	dir := t.TempDir()
	m := New(0x10000, CodeAddr)

	// A regular file (S_IFREG) is created empty, with its
	// permission bits.
	reg := filepath.Join(dir, "reg")
	putPath(t, m, reg)
	if ret := m.syscallForTest(SysMknodat, atFDCWD, pathAddr, sIFREG|0o640, 0); ret != 0 {
		t.Fatalf("mknodat regular = %d, want 0", int64(ret))
	}
	if info, err := os.Stat(reg); err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
		t.Fatalf("regular node wrong: %v %v", info, err)
	} else if info.Mode().Perm() != 0o640 {
		t.Fatalf("regular mode = %o, want 640", info.Mode().Perm())
	}
	// Type 0 is a regular file too, and creating either again is
	// EEXIST.
	plain := filepath.Join(dir, "plain")
	putPath(t, m, plain)
	if ret := m.syscallForTest(SysMknodat, atFDCWD, pathAddr, 0o644, 0); ret != 0 {
		t.Fatalf("mknodat type 0 = %d, want 0", int64(ret))
	}
	putPath(t, m, reg)
	if ret := m.syscallForTest(SysMknodat, atFDCWD, pathAddr, sIFREG|0o644, 0); ret != eexist {
		t.Fatalf("mknodat again = %d, want EEXIST", int64(ret))
	}

	// A FIFO is a named pipe on the host.
	fifo := filepath.Join(dir, "fifo")
	putPath(t, m, fifo)
	if ret := m.syscallForTest(SysMknodat, atFDCWD, pathAddr, sIFIFO|0o644, 0); ret != 0 {
		t.Fatalf("mknodat fifo = %d, want 0", int64(ret))
	}
	if info, err := os.Stat(fifo); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("fifo node wrong: %v %v", info, err)
	}

	// Devices and directories are EPERM (the guest has no
	// CAP_MKNOD), a symlink type is EINVAL, and an empty path is
	// ENOENT.
	dev := filepath.Join(dir, "null")
	putPath(t, m, dev)
	if ret := m.syscallForTest(SysMknodat, atFDCWD, pathAddr, sIFCHR|0o666, 0x103); ret != eperm {
		t.Fatalf("mknodat char device = %d, want EPERM", int64(ret))
	}
	if _, err := os.Stat(dev); !os.IsNotExist(err) {
		t.Fatalf("device node was created: %v", err)
	}
	if ret := m.syscallForTest(SysMknodat, atFDCWD, pathAddr, sIFDIR|0o755, 0); ret != eperm {
		t.Fatalf("mknodat directory = %d, want EPERM", int64(ret))
	}
	if ret := m.syscallForTest(SysMknodat, atFDCWD, pathAddr, sIFLNK|0o777, 0); ret != einval {
		t.Fatalf("mknodat symlink = %d, want EINVAL", int64(ret))
	}
	putPath(t, m, "")
	if ret := m.syscallForTest(SysMknodat, atFDCWD, pathAddr, sIFREG|0o644, 0); ret != enoent {
		t.Fatalf("mknodat empty path = %d, want ENOENT", int64(ret))
	}
}

func TestMknodatInsideRoot(t *testing.T) {
	root := t.TempDir()
	m := New(0x10000, CodeAddr)
	m.Root = root
	putPath(t, m, "/fifo")
	if ret := m.syscallForTest(SysMknodat, atFDCWD, pathAddr, sIFIFO|0o644, 0); ret != 0 {
		t.Fatalf("mknodat in root = %d, want 0", int64(ret))
	}
	if info, err := os.Stat(filepath.Join(root, "fifo")); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("fifo not created inside root: %v %v", info, err)
	}
}

func TestNameSyscallsInsideRoot(t *testing.T) {
	root := t.TempDir()
	m := New(0x10000, CodeAddr)
	m.Root = root

	putPath(t, m, "/sub")
	if ret := m.syscallForTest(SysMkdirat, atFDCWD, pathAddr, 0o755, 0); ret != 0 {
		t.Fatalf("mkdirat in root = %d, want 0", int64(ret))
	}
	if info, err := os.Stat(filepath.Join(root, "sub")); err != nil || !info.IsDir() {
		t.Fatalf("directory not created inside root: %v", err)
	}
	// A symlink created inside the root keeps its guest target
	// verbatim, and readlinkat returns it unchanged.
	putPathAt(t, m, pathAddr, "/sub")
	putPathAt(t, m, path2Addr, "/dirlink")
	if ret := m.syscallForTest(SysSymlinkat, pathAddr, atFDCWD, path2Addr, 0); ret != 0 {
		t.Fatalf("symlinkat in root = %d, want 0", int64(ret))
	}
	putPath(t, m, "/dirlink")
	if ret := m.syscallForTest(SysReadlinkat, atFDCWD, pathAddr, bufAddr, 64); ret != 4 {
		t.Fatalf("readlinkat in root = %d, want 4", ret)
	}
	buf := make([]byte, 4)
	if err := m.Mem.ReadBytes(bufAddr, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "/sub" {
		t.Fatalf("readlinkat = %q, want /sub", buf)
	}
	// renameat inside the root moves the entry inside the root.
	putPathAt(t, m, pathAddr, "/sub")
	putPathAt(t, m, path2Addr, "/moved")
	if ret := m.syscallForTest(SysRenameat, atFDCWD, pathAddr, atFDCWD, path2Addr); ret != 0 {
		t.Fatalf("renameat in root = %d, want 0", int64(ret))
	}
	if _, err := os.Stat(filepath.Join(root, "moved")); err != nil {
		t.Fatalf("renamed directory missing inside root: %v", err)
	}
}
