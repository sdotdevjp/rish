package machine

import (
	"os"
	"time"
)

// Name and metadata syscalls: the operations that create, move and
// describe directory entries rather than opening them. BusyBox's
// mkdir, ln, mv, chmod, chown, touch, readlink and truncate applets
// live here; until these existed they all failed with ENOSYS.
//
// Syscall numbers and constants follow the asm-generic ABI used by
// RISC-V Linux: mknodat=33, mkdirat=34, symlinkat=36, linkat=37,
// renameat=38,
// truncate=45, ftruncate=46, faccessat=48, fchmod=52, fchmodat=53,
// fchownat=54, fchown=55, readlinkat=78, utimensat=88,
// renameat2=276, fchmodat2=452, AT_SYMLINK_NOFOLLOW=0x100,
// AT_SYMLINK_FOLLOW=0x400, AT_EMPTY_PATH=0x1000.

const (
	eperm      = ^uint64(0)  // -1
	eexist     = ^uint64(16) // -17
	eopnotsupp = ^uint64(94) // -95
)

const (
	atSymlinkNoFollow = 0x100
	atSymlinkFollow   = 0x400
	atEmptyPath       = 0x1000
)

// File types in a mknodat mode (the S_IFMT field).
const (
	sIFMT   = 0o170000
	sIFIFO  = 0o010000
	sIFCHR  = 0o020000
	sIFDIR  = 0o040000
	sIFBLK  = 0o060000
	sIFREG  = 0o100000
	sIFLNK  = 0o120000
	sIFSOCK = 0o140000
)

// mknodat creates a filesystem node, following the kernel's
// may_mknod rules (fs/namei.c): a regular file (type S_IFREG or 0),
// a FIFO and a socket node need no privilege, a directory is
// EPERM, and any other type — a symlink included — is EINVAL.
// Character and block devices need CAP_MKNOD in the kernel; the
// guest is an unprivileged uid 1000 with no capabilities, so they
// are refused with EPERM rather than created with whatever
// privilege the host process happens to have. dev is meaningful
// only for devices and is therefore never used here. Creation is
// exclusive: an existing entry is EEXIST, as the kernel reports.
func (m *Machine) mknodat(dirfd, pathAddr, mode, dev uint64) uint64 {
	path, err := m.readGuestString(pathAddr)
	if err != nil {
		return efault
	}
	if path == "" {
		return enoent
	}
	switch mode & sIFMT {
	case 0, sIFREG, sIFIFO, sIFSOCK:
		// created below
	case sIFDIR, sIFCHR, sIFBLK:
		return eperm
	default:
		return einval
	}
	hostPath, _, ret := m.translatePath(dirfd, path, false)
	if ret != 0 {
		return ret
	}
	if mode&sIFMT == sIFIFO || mode&sIFMT == sIFSOCK {
		// The type bits ride along; the permission bits carry
		// the guest's umask, applied in mknodSpecial.
		return mknodSpecial(hostPath, mode&sIFMT|m.createMode(mode))
	}
	perm := m.createMode(mode)
	f, err := os.OpenFile(hostPath, os.O_RDWR|os.O_CREATE|os.O_EXCL,
		os.FileMode(perm))
	if err != nil {
		return errnoRet(err)
	}
	// O_EXCL means this open created the file: undo the host
	// process's own umask, as in openat.
	if err := f.Chmod(os.FileMode(perm)); err != nil {
		f.Close()
		return errnoRet(err)
	}
	if err := f.Close(); err != nil {
		return errnoRet(err)
	}
	return 0
}

// mkdirat creates a directory. The final component is the new entry,
// so it is not followed if a symlink somehow already sits there —
// the host mkdir reports EEXIST either way.
func (m *Machine) mkdirat(dirfd, pathAddr, mode uint64) uint64 {
	path, err := m.readGuestString(pathAddr)
	if err != nil {
		return efault
	}
	if path == "" {
		return enoent
	}
	hostPath, _, ret := m.translatePath(dirfd, path, false)
	if ret != 0 {
		return ret
	}
	perm := m.createMode(mode)
	if err := os.Mkdir(hostPath, os.FileMode(perm)); err != nil {
		return errnoRet(err)
	}
	// A successful mkdir always creates the entry: undo the host
	// process's own umask, as in openat.
	if err := os.Chmod(hostPath, os.FileMode(perm)); err != nil {
		return errnoRet(err)
	}
	return 0
}

// symlinkat creates a symlink whose contents are the guest's target
// string, stored verbatim: a target is a guest path, never a host
// path, and it is not required to exist.
func (m *Machine) symlinkat(targetAddr, newdirfd, linkpathAddr uint64) uint64 {
	target, err := m.readGuestString(targetAddr)
	if err != nil {
		return efault
	}
	linkpath, err := m.readGuestString(linkpathAddr)
	if err != nil {
		return efault
	}
	if linkpath == "" {
		return enoent
	}
	hostPath, _, ret := m.translatePath(newdirfd, linkpath, false)
	if ret != 0 {
		return ret
	}
	if err := os.Symlink(target, hostPath); err != nil {
		return errnoRet(err)
	}
	return 0
}

// linkat creates a hard link. The old path is followed only with
// AT_SYMLINK_FOLLOW; with AT_EMPTY_PATH and an empty old path the
// old descriptor itself is the file to link.
func (m *Machine) linkat(olddirfd, oldpathAddr, newdirfd, newpathAddr, flags uint64) uint64 {
	oldpath, err := m.readGuestString(oldpathAddr)
	if err != nil {
		return efault
	}
	newpath, err := m.readGuestString(newpathAddr)
	if err != nil {
		return efault
	}
	if newpath == "" {
		return enoent
	}
	var hostOld string
	if oldpath == "" && flags&atEmptyPath != 0 {
		d := m.desc(olddirfd)
		if d == nil || d.kind != descFile {
			return ebadf
		}
		hostOld = d.file.Name()
	} else {
		host, _, ret := m.translatePath(olddirfd, oldpath, flags&atSymlinkFollow != 0)
		if ret != 0 {
			return ret
		}
		hostOld = host
	}
	hostNew, _, ret := m.translatePath(newdirfd, newpath, false)
	if ret != 0 {
		return ret
	}
	if err := os.Link(hostOld, hostNew); err != nil {
		return errnoRet(err)
	}
	return 0
}

// renamePaths resolves the two paths of a rename: neither side
// follows a final symlink, because rename moves the entry itself.
func (m *Machine) renamePaths(olddirfd, oldpathAddr, newdirfd, newpathAddr uint64) (string, string, uint64) {
	oldpath, err := m.readGuestString(oldpathAddr)
	if err != nil {
		return "", "", efault
	}
	newpath, err := m.readGuestString(newpathAddr)
	if err != nil {
		return "", "", efault
	}
	if oldpath == "" || newpath == "" {
		return "", "", enoent
	}
	hostOld, _, ret := m.translatePath(olddirfd, oldpath, false)
	if ret != 0 {
		return "", "", ret
	}
	hostNew, _, ret := m.translatePath(newdirfd, newpath, false)
	if ret != 0 {
		return "", "", ret
	}
	return hostOld, hostNew, 0
}

func (m *Machine) renameat(olddirfd, oldpathAddr, newdirfd, newpathAddr uint64) uint64 {
	hostOld, hostNew, ret := m.renamePaths(olddirfd, oldpathAddr, newdirfd, newpathAddr)
	if ret != 0 {
		return ret
	}
	if err := os.Rename(hostOld, hostNew); err != nil {
		return errnoRet(err)
	}
	return 0
}

// renameat2 is renameat plus flags. Only the plain rename and
// RENAME_NOREPLACE are modelled: NOREPLACE is an existence check
// before the rename (the host offers no portable atomic form, and
// rish runs one guest at a time, so nothing can create the target
// in between). RENAME_EXCHANGE and RENAME_WHITEOUT have no host
// equivalent here and are refused with EINVAL, as a filesystem
// that does not support them refuses them.
func (m *Machine) renameat2(olddirfd, oldpathAddr, newdirfd, newpathAddr, flags uint64) uint64 {
	const renameNoreplace = 1
	if flags&^renameNoreplace != 0 {
		return einval
	}
	hostOld, hostNew, ret := m.renamePaths(olddirfd, oldpathAddr, newdirfd, newpathAddr)
	if ret != 0 {
		return ret
	}
	if flags&renameNoreplace != 0 {
		if _, err := os.Lstat(hostNew); err == nil {
			return eexist
		} else if !os.IsNotExist(err) {
			return errnoRet(err)
		}
	}
	if err := os.Rename(hostOld, hostNew); err != nil {
		return errnoRet(err)
	}
	return 0
}

// readlinkat copies a symlink's target into the guest buffer,
// truncating silently to bufsiz and never appending a NUL, as the
// kernel does. The target text is a guest path, returned verbatim.
func (m *Machine) readlinkat(dirfd, pathAddr, buf, bufsiz uint64) uint64 {
	if bufsiz == 0 {
		return einval
	}
	path, err := m.readGuestString(pathAddr)
	if err != nil {
		return efault
	}
	if path == "" {
		return enoent
	}
	hostPath, _, ret := m.translatePath(dirfd, path, false)
	if ret != 0 {
		return ret
	}
	target, err := os.Readlink(hostPath)
	if err != nil {
		return errnoRet(err)
	}
	n := uint64(len(target))
	if n > bufsiz {
		n = bufsiz
	}
	if err := m.Mem.WriteBytes(buf, []byte(target[:n])); err != nil {
		return efault
	}
	return n
}

// faccessat checks existence and permissions. The guest uid is the
// fake 1000 the id syscalls report, while the host process runs as
// the real user, so the host access check is the honest answer
// available. AT_EACCESS (0x200) is accepted and treated the same:
// rish models no separate effective identity.
func (m *Machine) faccessat(dirfd, pathAddr, mode, flags uint64) uint64 {
	path, err := m.readGuestString(pathAddr)
	if err != nil {
		return efault
	}
	if path == "" {
		return enoent
	}
	hostPath, _, ret := m.translatePath(dirfd, path, flags&atSymlinkNoFollow == 0)
	if ret != 0 {
		return ret
	}
	if err := accessHost(hostPath, uint32(mode)); err != nil {
		return errnoRet(err)
	}
	return 0
}

// fchmod changes the permission bits of an open file.
func (m *Machine) fchmod(fd, mode uint64) uint64 {
	d := m.desc(fd)
	if d == nil {
		return ebadf
	}
	if d.kind != descFile {
		return einval
	}
	if err := d.file.Chmod(os.FileMode(mode & 0o7777)); err != nil {
		return errnoRet(err)
	}
	return 0
}

// fchmodat changes the permission bits of a named file. The
// syscall takes no flags (the kernel defines it with three
// arguments, and musl's callers leave the fourth register
// unset): a symlink in the final component is always followed,
// because chmod has no operation on a link itself.
func (m *Machine) fchmodat(dirfd, pathAddr, mode uint64) uint64 {
	path, err := m.readGuestString(pathAddr)
	if err != nil {
		return efault
	}
	if path == "" {
		return enoent
	}
	hostPath, _, ret := m.translatePath(dirfd, path, true)
	if ret != 0 {
		return ret
	}
	if err := os.Chmod(hostPath, os.FileMode(mode&0o7777)); err != nil {
		return errnoRet(err)
	}
	return 0
}

// fchmodat2 is fchmodat plus a flags argument. The only flag is
// AT_SYMLINK_NOFOLLOW, and with it a symlink itself cannot be
// chmodded — Linux has no such operation and answers
// EOPNOTSUPP — while without it the target is chmodded, as
// fchmodat does. Any other flag bit is EINVAL.
func (m *Machine) fchmodat2(dirfd, pathAddr, mode, flags uint64) uint64 {
	if flags&^atSymlinkNoFollow != 0 {
		return einval
	}
	path, err := m.readGuestString(pathAddr)
	if err != nil {
		return efault
	}
	if path == "" {
		return enoent
	}
	nofollow := flags&atSymlinkNoFollow != 0
	hostPath, _, ret := m.translatePath(dirfd, path, !nofollow)
	if ret != 0 {
		return ret
	}
	if nofollow {
		if info, err := os.Lstat(hostPath); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return eopnotsupp
		} else if err != nil {
			return errnoRet(err)
		}
	}
	if err := os.Chmod(hostPath, os.FileMode(mode&0o7777)); err != nil {
		return errnoRet(err)
	}
	return 0
}

// chownIDs converts the guest's uid/gid arguments: the syscall
// takes unsigned 32-bit values where -1 (0xffffffff) leaves that
// id unchanged, which the host chown calls also honour.
func chownIDs(uid, gid uint64) (int, int) {
	return int(int32(uint32(uid))), int(int32(uint32(gid)))
}

// fchown changes the owner of an open file.
func (m *Machine) fchown(fd, uid, gid uint64) uint64 {
	d := m.desc(fd)
	if d == nil {
		return ebadf
	}
	if d.kind != descFile {
		return einval
	}
	u, g := chownIDs(uid, gid)
	if err := d.file.Chown(u, g); err != nil {
		return errnoRet(err)
	}
	return 0
}

// fchownat changes the owner of a named file, or of the descriptor
// itself with AT_EMPTY_PATH and an empty path.
func (m *Machine) fchownat(dirfd, pathAddr, uid, gid, flags uint64) uint64 {
	path, err := m.readGuestString(pathAddr)
	if err != nil {
		return efault
	}
	u, g := chownIDs(uid, gid)
	if path == "" && flags&atEmptyPath != 0 {
		return m.fchown(dirfd, uid, gid)
	}
	if path == "" {
		return enoent
	}
	nofollow := flags&atSymlinkNoFollow != 0
	hostPath, _, ret := m.translatePath(dirfd, path, !nofollow)
	if ret != 0 {
		return ret
	}
	var cerr error
	if nofollow {
		cerr = os.Lchown(hostPath, u, g)
	} else {
		cerr = os.Chown(hostPath, u, g)
	}
	if cerr != nil {
		return errnoRet(cerr)
	}
	return 0
}

// truncatePath sets the length of a named file.
func (m *Machine) truncatePath(pathAddr, length uint64) uint64 {
	path, err := m.readGuestString(pathAddr)
	if err != nil {
		return efault
	}
	if path == "" {
		return enoent
	}
	hostPath, _, ret := m.translatePath(atFDCWD, path, true)
	if ret != 0 {
		return ret
	}
	if err := os.Truncate(hostPath, int64(length)); err != nil {
		return errnoRet(err)
	}
	return 0
}

// ftruncate sets the length of an open file.
func (m *Machine) ftruncate(fd, length uint64) uint64 {
	d := m.desc(fd)
	if d == nil {
		return ebadf
	}
	if d.kind != descFile {
		return einval
	}
	if err := d.file.Truncate(int64(length)); err != nil {
		return errnoRet(err)
	}
	return 0
}

// utimensat sets a file's access and modification times. times is
// the guest address of two struct timespec (atime, mtime), or 0 to
// set both to now. A tv_nsec of UTIME_NOW (1073741823) sets that
// time to now and UTIME_OMIT (1073741822) leaves it unchanged; any
// other out-of-range tv_nsec is EINVAL. An empty path with
// AT_EMPTY_PATH operates on the descriptor.
func (m *Machine) utimensat(dirfd, pathAddr, timesAddr, flags uint64) uint64 {
	const (
		utimeNow  = 1073741823
		utimeOmit = 1073741822
	)
	path, err := m.readGuestString(pathAddr)
	if err != nil {
		return efault
	}
	nofollow := flags&atSymlinkNoFollow != 0

	// Resolve the host path and the file's current times first:
	// UTIME_OMIT needs them, and the stat doubles as the
	// existence and symlink checks.
	var hostPath string
	var info os.FileInfo
	if path == "" && flags&atEmptyPath != 0 {
		d := m.desc(dirfd)
		if d == nil || d.kind != descFile {
			return ebadf
		}
		hostPath = d.file.Name()
		info, err = d.file.Stat()
		if err != nil {
			return errnoRet(err)
		}
	} else {
		if path == "" {
			return enoent
		}
		host, _, ret := m.translatePath(dirfd, path, !nofollow)
		if ret != 0 {
			return ret
		}
		hostPath = host
		if nofollow {
			info, err = os.Lstat(hostPath)
		} else {
			info, err = os.Stat(hostPath)
		}
		if err != nil {
			return errnoRet(err)
		}
	}

	now := time.Now()
	atime, mtime := now, now
	if timesAddr != 0 {
		curA, curM := fileTimes(info)
		atime, mtime = curA, curM
		for i, dst := range []*time.Time{&atime, &mtime} {
			sec, err := m.Mem.ReadUint64(timesAddr + uint64(i)*16)
			if err != nil {
				return efault
			}
			nsec, err := m.Mem.ReadUint64(timesAddr + uint64(i)*16 + 8)
			if err != nil {
				return efault
			}
			switch {
			case nsec == utimeNow:
				*dst = now
			case nsec == utimeOmit:
				// keep the current time fetched above
			case nsec < 1_000_000_000:
				*dst = time.Unix(int64(sec), int64(nsec))
			default:
				return einval
			}
		}
	}

	if nofollow && info.Mode()&os.ModeSymlink != 0 {
		// os.Chtimes follows the link; setting a symlink's own
		// times needs the host utimensat (names_host.go).
		return lutimens(hostPath, atime, mtime)
	}
	if err := os.Chtimes(hostPath, atime, mtime); err != nil {
		return errnoRet(err)
	}
	return 0
}

// fileTimes returns a file's current access and modification
// times. Hosts that expose no access time in their stat structure
// report the modification time for both.
func fileTimes(info os.FileInfo) (atime, mtime time.Time) {
	mtime = info.ModTime()
	if t, ok := statAtime(info); ok {
		return t, mtime
	}
	return mtime, mtime
}
