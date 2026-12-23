package machine

import (
	"os"
	"path/filepath"
	"testing"
)

// permOf returns a host path's permission bits.
func permOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

// TestUmaskAppliesToCreation checks that the guest's umask, not
// the host process's, decides the permission bits of everything
// the guest creates: a file through openat(O_CREAT), a directory
// through mkdirat, and regular and FIFO nodes through mknodat.
// The host process running this test has its own umask, so a mode
// that survives intact under a guest umask of 0 also proves the
// creation paths undo the host's mask instead of inheriting it.
func TestUmaskAppliesToCreation(t *testing.T) {
	dir := t.TempDir()
	m := New(0x10000, CodeAddr)
	if ret := m.syscallForTest(SysUmask, 0o077, 0, 0, 0); ret != 0o022 {
		t.Fatalf("umask(077) old = %o, want 022", ret)
	}

	// openat with O_CREAT and mode 0666 creates the file 0600.
	file := filepath.Join(dir, "file")
	putPath(t, m, file)
	fd := m.syscallForTest(SysOpenat, atFDCWD, pathAddr, oCreat|2, 0o666)
	if int64(fd) < 0 {
		t.Fatalf("openat O_CREAT = %d, want a descriptor", int64(fd))
	}
	if got := permOf(t, file); got != 0o600 {
		t.Fatalf("created file perm = %o, want 600", got)
	}
	// Opening the now-existing file with O_CREAT and a different
	// mode leaves its mode alone, as on Linux.
	if ret := m.syscallForTest(SysOpenat, atFDCWD, pathAddr, oCreat|2, 0o777); int64(ret) < 0 {
		t.Fatalf("openat existing = %d, want a descriptor", int64(ret))
	}
	if got := permOf(t, file); got != 0o600 {
		t.Fatalf("existing file perm = %o, want 600 (unchanged)", got)
	}

	// mkdirat with mode 0777 creates the directory 0700.
	sub := filepath.Join(dir, "sub")
	putPath(t, m, sub)
	if ret := m.syscallForTest(SysMkdirat, atFDCWD, pathAddr, 0o777, 0); ret != 0 {
		t.Fatalf("mkdirat = %d, want 0", int64(ret))
	}
	if got := permOf(t, sub); got != 0o700 {
		t.Fatalf("created dir perm = %o, want 700", got)
	}

	// mknodat: a regular file and a FIFO, both 0666 -> 0600.
	node := filepath.Join(dir, "node")
	putPath(t, m, node)
	if ret := m.syscallForTest(SysMknodat, atFDCWD, pathAddr, sIFREG|0o666, 0); ret != 0 {
		t.Fatalf("mknodat regular = %d, want 0", int64(ret))
	}
	if got := permOf(t, node); got != 0o600 {
		t.Fatalf("mknod file perm = %o, want 600", got)
	}
	fifo := filepath.Join(dir, "fifo")
	putPath(t, m, fifo)
	if ret := m.syscallForTest(SysMknodat, atFDCWD, pathAddr, sIFIFO|0o666, 0); ret != 0 {
		t.Fatalf("mknodat fifo = %d, want 0", int64(ret))
	}
	info, err := os.Stat(fifo)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeNamedPipe == 0 || info.Mode().Perm() != 0o600 {
		t.Fatalf("fifo mode = %v, want named pipe with perm 600", info.Mode())
	}

	// With the guest umask cleared, creation modes survive in
	// full even though the host process's own umask still applies
	// to the host calls underneath.
	if ret := m.syscallForTest(SysUmask, 0, 0, 0, 0); ret != 0o077 {
		t.Fatalf("umask(0) old = %o, want 077", ret)
	}
	full := filepath.Join(dir, "full")
	putPath(t, m, full)
	if ret := m.syscallForTest(SysOpenat, atFDCWD, pathAddr, oCreat|2, 0o666); int64(ret) < 0 {
		t.Fatalf("openat umask 0 = %d, want a descriptor", int64(ret))
	}
	if got := permOf(t, full); got != 0o666 {
		t.Fatalf("umask 0 file perm = %o, want 666", got)
	}
}
