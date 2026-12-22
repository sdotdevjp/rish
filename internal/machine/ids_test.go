package machine

import "testing"

func TestIdentitySyscallNumbers(t *testing.T) {
	// The asm-generic numbering the constants must follow; the
	// identity block was shifted by one slot before this test.
	want := map[string]uint64{
		"setpgid": SysSetpgid, "getpgid": SysGetpgid, "getsid": SysGetsid,
		"setsid": SysSetsid, "getgroups": SysGetgroups, "umask": SysUmask,
		"getpid": SysGetpid, "getppid": SysGetppid, "getuid": SysGetuid,
		"geteuid": SysGeteuid, "getgid": SysGetgid, "getegid": SysGetegid,
		"gettid": SysGettid,
	}
	exp := map[string]uint64{
		"setpgid": 154, "getpgid": 155, "getsid": 156, "setsid": 157,
		"getgroups": 158, "umask": 166, "getpid": 172, "getppid": 173,
		"getuid": 174, "geteuid": 175, "getgid": 176, "getegid": 177,
		"gettid": 178,
	}
	for name, got := range want {
		if got != exp[name] {
			t.Errorf("%s = %d, want %d", name, got, exp[name])
		}
	}
}

func TestInitialIdentity(t *testing.T) {
	m := New(0x10000, CodeAddr)
	if ret := m.syscallForTest(SysGetpid, 0, 0, 0, 0); ret != 1 {
		t.Fatalf("getpid = %d, want 1", ret)
	}
	if ret := m.syscallForTest(SysGetppid, 0, 0, 0, 0); ret != 0 {
		t.Fatalf("getppid = %d, want 0", ret)
	}
	if ret := m.syscallForTest(SysGetegid, 0, 0, 0, 0); ret != 1000 {
		t.Fatalf("getegid = %d, want 1000 (was ENOSYS before)", int64(ret))
	}
	if ret := m.syscallForTest(SysGetpgid, 0, 0, 0, 0); ret != 1 {
		t.Fatalf("getpgid(0) = %d, want 1", ret)
	}
	if ret := m.syscallForTest(SysGetsid, 0, 0, 0, 0); ret != 1 {
		t.Fatalf("getsid(0) = %d, want 1", ret)
	}
	if ret := m.syscallForTest(SysGetgroups, 0, 0, 0, 0); ret != 0 {
		t.Fatalf("getgroups = %d, want 0", ret)
	}
	if ret := m.syscallForTest(SysGetpgid, 999, 0, 0, 0); ret != esrch {
		t.Fatalf("getpgid(999) = %d, want ESRCH", int64(ret))
	}
	// The initial process leads its group, so setsid is EPERM.
	if ret := m.syscallForTest(SysSetsid, 0, 0, 0, 0); ret != eperm {
		t.Fatalf("setsid = %d, want EPERM", int64(ret))
	}
}

func TestUmaskRoundTrip(t *testing.T) {
	m := New(0x10000, CodeAddr)
	if ret := m.syscallForTest(SysUmask, 0o077, 0, 0, 0); ret != 0o022 {
		t.Fatalf("umask(077) old = %o, want 022", ret)
	}
	if ret := m.syscallForTest(SysUmask, 0o022, 0, 0, 0); ret != 0o077 {
		t.Fatalf("umask(022) old = %o, want 077", ret)
	}
	// Bits above 0777 are discarded, as the kernel masks them.
	if ret := m.syscallForTest(SysUmask, 0o7777, 0, 0, 0); ret != 0o022 {
		t.Fatalf("umask old = %o, want 022", ret)
	}
	if m.umask != 0o777 {
		t.Fatalf("stored umask = %o, want 777", m.umask)
	}
}

func TestSetpgidSelf(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.pidVal()
	if ret := m.syscallForTest(SysSetpgid, 0, 42, 0, 0); ret != 0 {
		t.Fatalf("setpgid(0,42) = %d, want 0", int64(ret))
	}
	if ret := m.syscallForTest(SysGetpgid, 0, 0, 0, 0); ret != 42 {
		t.Fatalf("getpgid(0) = %d, want 42", ret)
	}
	if ret := m.syscallForTest(SysSetpgid, 999, 42, 0, 0); ret != esrch {
		t.Fatalf("setpgid(999,42) = %d, want ESRCH", int64(ret))
	}
	// No longer a group leader, so setsid now succeeds.
	if ret := m.syscallForTest(SysSetsid, 0, 0, 0, 0); ret != 1 {
		t.Fatalf("setsid = %d, want pid 1", ret)
	}
	if ret := m.syscallForTest(SysGetsid, 0, 0, 0, 0); ret != 1 {
		t.Fatalf("getsid(0) = %d, want 1", ret)
	}
}
