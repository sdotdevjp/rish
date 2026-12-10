package machine

import (
	"os"
	"path/filepath"
	"testing"
)

// makeRootfs builds a tiny guest root in a temp dir:
//
//	/etc/motd          regular file
//	/bin/tool          regular file
//	/bin/sh -> /bin/tool        absolute symlink
//	/etc/os-release -> ../usr/lib/os-release   relative symlink
//	/usr/lib/os-release regular file
//	/escape -> /etc/motd        absolute symlink (must stay inside)
func makeRootfs(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{"etc", "bin", "usr/lib"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"etc/motd":           "welcome\n",
		"bin/tool":           "tool-bytes",
		"usr/lib/os-release": "ID=alpine\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	links := map[string]string{
		"bin/sh":         "/bin/tool",
		"etc/os-release": "../usr/lib/os-release",
		"escape":         "/etc/motd",
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestResolveGuestAbsoluteAndRelative(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.Root = makeRootfs(t)
	host, resolved, err := m.resolveGuest("/", "/etc/motd", true)
	if err != nil {
		t.Fatal(err)
	}
	if resolved != "/etc/motd" || host != filepath.Join(m.Root, "etc/motd") {
		t.Errorf("resolve /etc/motd = %q, %q", resolved, host)
	}
	// Relative to a base directory.
	host, resolved, err = m.resolveGuest("/etc", "motd", true)
	if err != nil {
		t.Fatal(err)
	}
	if resolved != "/etc/motd" || host != filepath.Join(m.Root, "etc/motd") {
		t.Errorf("resolve etc+motd = %q, %q", resolved, host)
	}
}

func TestResolveGuestSymlinksStayInsideRoot(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.Root = makeRootfs(t)
	// Absolute symlink target restarts at the guest root, not the
	// host root.
	_, resolved, err := m.resolveGuest("/", "/bin/sh", true)
	if err != nil {
		t.Fatal(err)
	}
	if resolved != "/bin/tool" {
		t.Errorf("resolve /bin/sh = %q, want /bin/tool", resolved)
	}
	// Relative symlink target resolves from the link's directory.
	host, resolved, err := m.resolveGuest("/", "/etc/os-release", true)
	if err != nil {
		t.Fatal(err)
	}
	if resolved != "/usr/lib/os-release" {
		t.Errorf("resolve /etc/os-release = %q, want /usr/lib/os-release", resolved)
	}
	b, err := os.ReadFile(host)
	if err != nil || string(b) != "ID=alpine\n" {
		t.Errorf("read resolved = %q, %v", b, err)
	}
	// Without followFinal, the link itself is the result.
	_, resolved, err = m.resolveGuest("/", "/bin/sh", false)
	if err != nil {
		t.Fatal(err)
	}
	if resolved != "/bin/sh" {
		t.Errorf("resolve nofollow /bin/sh = %q, want /bin/sh", resolved)
	}
}

func TestResolveGuestDotDotClampsAtRoot(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.Root = makeRootfs(t)
	_, resolved, err := m.resolveGuest("/", "/../../etc/motd", true)
	if err != nil {
		t.Fatal(err)
	}
	if resolved != "/etc/motd" {
		t.Errorf("resolve /../../etc/motd = %q, want /etc/motd", resolved)
	}
	_, resolved, err = m.resolveGuest("/etc", "../bin/tool", true)
	if err != nil {
		t.Fatal(err)
	}
	if resolved != "/bin/tool" {
		t.Errorf("resolve etc+../bin/tool = %q, want /bin/tool", resolved)
	}
}

// In root mode the guest reads files inside the root through
// openat, its cwd is the guest path, and ".." cannot escape.
func TestRootModeOpenatChdirGetcwd(t *testing.T) {
	root := makeRootfs(t)
	m := New(0x10000, CodeAddr)
	m.Root = root

	putPath(t, m, "/etc/motd")
	fd := m.syscallForTest(SysOpenat, atFDCWD, pathAddr, 0, 0)
	if int64(fd) < 0 {
		t.Fatalf("openat /etc/motd = %d", int64(fd))
	}
	n := m.syscallForTest(SysRead, fd, bufAddr, 4096, 0)
	got := make([]byte, n)
	if err := m.Mem.ReadBytes(bufAddr, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != "welcome\n" {
		t.Errorf("read = %q, want %q", got, "welcome\n")
	}

	// chdir to /etc, then a relative open finds motd, and getcwd
	// reports the guest path.
	putPath(t, m, "/etc")
	if ret := m.syscallForTest(SysChdir, pathAddr, 0, 0, 0); ret != 0 {
		t.Fatalf("chdir = %d", int64(ret))
	}
	if ret := m.syscallForTest(SysGetcwd, bufAddr, 4096, 0, 0); ret != 5 {
		t.Fatalf("getcwd len = %d, want 5", ret)
	}
	cwd := make([]byte, 4)
	if err := m.Mem.ReadBytes(bufAddr, cwd); err != nil {
		t.Fatal(err)
	}
	if string(cwd) != "/etc" {
		t.Errorf("getcwd = %q, want /etc", cwd)
	}
	putPath(t, m, "motd")
	fd2 := m.syscallForTest(SysOpenat, atFDCWD, pathAddr, 0, 0)
	if int64(fd2) < 0 {
		t.Fatalf("openat relative motd = %d", int64(fd2))
	}
	// ../.. from /etc clamps at the guest root and still resolves.
	putPath(t, m, "../../etc/motd")
	if fd3 := m.syscallForTest(SysOpenat, atFDCWD, pathAddr, 0, 0); int64(fd3) < 0 {
		t.Errorf("openat ../../etc/motd = %d", int64(fd3))
	}
	// A path that only exists on the host is invisible.
	putPath(t, m, "/etc/hostname")
	if ret := m.syscallForTest(SysOpenat, atFDCWD, pathAddr, 0, 0); ret != enoent {
		t.Errorf("openat host-only path = %d, want -ENOENT", int64(ret))
	}
}
