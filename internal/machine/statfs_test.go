package machine

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// statfsAt reads the guest struct statfs field at byte offset
// off from statAddr.
func statfsField(t *testing.T, m *Machine, off int) uint64 {
	t.Helper()
	b := make([]byte, 8)
	if err := m.Mem.ReadBytes(statAddr+uint64(off), b); err != nil {
		t.Fatal(err)
	}
	return binary.LittleEndian.Uint64(b)
}

func TestStatfsMatchesHost(t *testing.T) {
	dir := t.TempDir()
	m := New(0x10000, CodeAddr)
	putPath(t, m, dir)
	if ret := m.syscallForTest(SysStatfs, pathAddr, statAddr, 0, 0); ret != 0 {
		t.Fatalf("statfs = %#x, want 0", ret)
	}
	var want syscall.Statfs_t
	if err := syscall.Statfs(dir, &want); err != nil {
		t.Fatal(err)
	}
	for _, f := range []struct {
		name string
		off  int
		want uint64
	}{
		{"f_type", 0, uint64(want.Type)},
		{"f_bsize", 8, uint64(want.Bsize)},
		{"f_blocks", 16, want.Blocks},
		{"f_bfree", 24, want.Bfree},
		{"f_bavail", 32, want.Bavail},
		{"f_files", 40, want.Files},
		{"f_ffree", 48, want.Ffree},
		{"f_namelen", 64, uint64(want.Namelen)},
		{"f_frsize", 72, uint64(want.Frsize)},
		{"f_flags", 80, uint64(want.Flags)},
	} {
		if got := statfsField(t, m, f.off); got != f.want {
			t.Errorf("%s = %d, want %d (host statfs)", f.name, got, f.want)
		}
	}
	// f_fsid is two int32 words at offset 56.
	b := make([]byte, 8)
	if err := m.Mem.ReadBytes(statAddr+56, b); err != nil {
		t.Fatal(err)
	}
	if got := int32(binary.LittleEndian.Uint32(b)); got != want.Fsid.X__val[0] {
		t.Errorf("f_fsid[0] = %d, want %d", got, want.Fsid.X__val[0])
	}
	if got := int32(binary.LittleEndian.Uint32(b[4:])); got != want.Fsid.X__val[1] {
		t.Errorf("f_fsid[1] = %d, want %d", got, want.Fsid.X__val[1])
	}
	// f_spare[4] stays zero.
	for off := 88; off < 120; off += 8 {
		if got := statfsField(t, m, off); got != 0 {
			t.Errorf("f_spare at %d = %d, want 0", off, got)
		}
	}
}

func TestStatfsErrors(t *testing.T) {
	m := New(0x10000, CodeAddr)
	// A missing path is ENOENT (-2).
	putPath(t, m, filepath.Join(t.TempDir(), "missing"))
	if ret := m.syscallForTest(SysStatfs, pathAddr, statAddr, 0, 0); ret != enoent {
		t.Errorf("statfs(missing) = %#x, want ENOENT (%#x)", ret, enoent)
	}
	// A path through a regular file is ENOTDIR (-20).
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	putPath(t, m, filepath.Join(file, "child"))
	if ret := m.syscallForTest(SysStatfs, pathAddr, statAddr, 0, 0); ret != enotdir {
		t.Errorf("statfs(file/child) = %#x, want ENOTDIR (%#x)", ret, enotdir)
	}
	// A bad buffer address is EFAULT once the host call succeeded.
	putPath(t, m, t.TempDir())
	if ret := m.syscallForTest(SysStatfs, pathAddr, 0xFFFFFFF0, 0, 0); ret != efault {
		t.Errorf("statfs(bad buf) = %#x, want EFAULT (%#x)", ret, efault)
	}
}

func TestFstatfsFilePipeAndBadFd(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.txt")
	if err := os.WriteFile(path, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(0x10000, CodeAddr)
	putPath(t, m, path)
	fd := m.syscallForTest(SysOpenat, atFDCWD, pathAddr, 0, 0)
	if fd != 3 {
		t.Fatalf("openat = %d, want fd 3", fd)
	}
	// fstatfs on the file agrees with statfs on its directory.
	if ret := m.syscallForTest(SysFstatfs, fd, statAddr, 0, 0); ret != 0 {
		t.Fatalf("fstatfs(file) = %#x, want 0", ret)
	}
	var want syscall.Statfs_t
	if err := syscall.Statfs(filepath.Dir(path), &want); err != nil {
		t.Fatal(err)
	}
	if got := statfsField(t, m, 0); got != uint64(want.Type) {
		t.Errorf("fstatfs f_type = %d, want %d", got, uint64(want.Type))
	}
	if got := statfsField(t, m, 16); got != want.Blocks {
		t.Errorf("fstatfs f_blocks = %d, want %d", got, want.Blocks)
	}
	// A pipe end reports PIPEFS_MAGIC and no blocks.
	fdsAddr := uint64(0x7000)
	if ret := m.syscallForTest(SysPipe2, fdsAddr, 0, 0, 0); ret != 0 {
		t.Fatalf("pipe2 = %#x, want 0", ret)
	}
	b := make([]byte, 4)
	if err := m.Mem.ReadBytes(fdsAddr, b); err != nil {
		t.Fatal(err)
	}
	readFd := uint64(binary.LittleEndian.Uint32(b))
	if ret := m.syscallForTest(SysFstatfs, readFd, statAddr, 0, 0); ret != 0 {
		t.Fatalf("fstatfs(pipe) = %#x, want 0", ret)
	}
	if got := statfsField(t, m, 0); got != pipefsMagic {
		t.Errorf("fstatfs(pipe) f_type = %#x, want PIPEFS_MAGIC %#x", got, uint64(pipefsMagic))
	}
	if got := statfsField(t, m, 16); got != 0 {
		t.Errorf("fstatfs(pipe) f_blocks = %d, want 0", got)
	}
	// A descriptor that is not open is EBADF.
	if ret := m.syscallForTest(SysFstatfs, 99, statAddr, 0, 0); ret != ebadf {
		t.Errorf("fstatfs(99) = %#x, want EBADF (%#x)", ret, ebadf)
	}
}
