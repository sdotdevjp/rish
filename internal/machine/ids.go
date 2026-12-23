package machine

// Process identity syscalls, following the RISC-V (asm-generic) ABI:
// setpgid=154, getpgid=155, getsid=156, setsid=157, getgroups=158,
// umask=166, getpid=172, getppid=173, getuid=174, geteuid=175,
// getgid=176, getegid=177, gettid=178.
//
// Until now the identity numbers from 173 on were shifted by one
// slot: 173 is getppid, not geteuid, and getegid (177) fell through
// to -ENOSYS, so a guest calling getegid failed and a guest calling
// getppid was told its parent was uid 1000. The uid/gid answers only
// looked right because every identity returns the same 1000.
//
// The process model (see proc.go) has one running process at a
// time. The initial process is pid 1, its parent is 0 (as for the
// kernel's own pid 1), and it starts as leader of its own process
// group and session (pgid = sid = pid). A forked child inherits its
// parent's group and session and records the parent as its ppid;
// clone saves and restores the parent's identity around the child,
// so the values a child changes never leak back. execve does not
// touch the identity, as on Linux.
//
// There are no supplementary groups: getgroups reports none, which
// is the state a process with an empty group set is in. umask is
// recorded and reported (the shell's umask builtin round-trips
// through it) and starts at 022, the conventional default. It is
// applied to file creation through createMode (see fs.go): the
// guest's mask, not the host process's, decides a new file's,
// directory's or node's permission bits.

// defaultUmask is the file creation mask the initial process
// starts with.
const defaultUmask = 0o022

// identityInit initialises the group, session and umask state on
// first use: the process leads its own group and session.
func (m *Machine) identityInit() {
	m.pidVal()
	if m.pgid == 0 {
		m.pgid = m.pid
		m.sid = m.pid
		m.umask = defaultUmask
	}
}

func (m *Machine) getppid() uint64 {
	m.identityInit()
	return m.ppid
}

// getpgid serves getpgid(pid): pid 0 means the caller. Another pid
// names no running process here, so it is ESRCH, as for a pid that
// does not exist. musl's getpgrp() is getpgid(0).
func (m *Machine) getpgid(pid uint64) uint64 {
	m.identityInit()
	if pid == 0 || pid == m.pid {
		return m.pgid
	}
	return esrch
}

// getsid serves getsid(pid), with the same pid rule as getpgid.
func (m *Machine) getsid(pid uint64) uint64 {
	m.identityInit()
	if pid == 0 || pid == m.pid {
		return m.sid
	}
	return esrch
}

// setsid starts a new session. A process group leader cannot: the
// kernel answers EPERM, and the initial process leads its group,
// so only a forked child (whose pid differs from its inherited
// pgid) can succeed — it becomes leader of a new group and
// session, both numbered by its pid.
func (m *Machine) setsid() uint64 {
	m.identityInit()
	if m.pgid == m.pid {
		return eperm
	}
	m.sid = m.pid
	m.pgid = m.pid
	return m.pid
}

// setpgid serves setpgid(pid, pgid) for the caller itself: pid 0
// or the caller's own pid, and pgid 0 means the target's pid. A
// pid naming another process is ESRCH — no other process is
// running to move. Moving into a group of another session cannot
// arise: the only session a group can be named in is the caller's.
func (m *Machine) setpgid(pid, pgid uint64) uint64 {
	m.identityInit()
	if pid != 0 && pid != m.pid {
		return esrch
	}
	if pgid == 0 {
		pgid = m.pid
	}
	m.pgid = pgid
	return 0
}

// getgroups reports no supplementary groups, whatever the buffer
// size: with a group count of zero there is nothing to copy and
// nothing that could overflow the buffer.
func (m *Machine) getgroups(size uint64) uint64 {
	m.identityInit()
	return 0
}

// umaskSys sets the file creation mask to mask&0777 and returns
// the previous mask, as umask(2) does — it never fails.
func (m *Machine) umaskSys(mask uint64) uint64 {
	m.identityInit()
	old := m.umask
	m.umask = mask & 0o777
	return old
}

// createMode applies the guest's file creation mask to a mode a
// creation syscall was given, as the kernel does for open(O_CREAT),
// mkdir, mknod and a unix socket's bind: the result is
// mode & ~umask over the permission and special bits (07777). The
// mask itself only ever holds 0777 bits (umaskSys masks it), so
// setuid, setgid and sticky bits in mode survive, as on Linux.
// The file type bits of a mknod mode are outside 07777 and are
// stripped here; callers that need them re-add them.
func (m *Machine) createMode(mode uint64) uint64 {
	m.identityInit()
	return mode & 0o7777 &^ m.umask
}
