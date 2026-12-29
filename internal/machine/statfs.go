package machine

import (
	"encoding/binary"
)

// statfs / fstatfs (asm-generic 43 and 44).
//
// Until now these fell through to -ENOSYS, which is what made
// BusyBox `df` fail with "Function not implemented" on every mount
// point it probed: df walks the mount table and calls statfs on
// each mount point to fill in its blocks / used / available
// columns. The values come from the host filesystem behind the
// guest path or descriptor, obtained per host platform by
// hostStatfsPath / hostStatfsFd (see statfs_linux.go and its
// siblings); the Web build has no host filesystem and answers
// ENOSYS there, as it does for sockets.
//
// struct statfs is the 120-byte asm-generic 64-bit layout
// (include/uapi/asm-generic/statfs.h): seven __statfs_word fields
// (f_type, f_bsize, f_blocks, f_bfree, f_bavail, f_files,
// f_ffree), the two-int32 f_fsid, then f_namelen, f_frsize and
// f_flags, and f_spare[4] which stays zero.

// statfsData is one filesystem's statistics in guest terms,
// already translated from whatever structure the host reports.
type statfsData struct {
	typ     uint64
	bsize   uint64
	blocks  uint64
	bfree   uint64
	bavail  uint64
	files   uint64
	ffree   uint64
	fsid    [2]int32
	namelen uint64
	frsize  uint64
	flags   uint64
}

// Filesystem type magics (include/uapi/linux/magic.h) for the
// synthetic descriptions that have no host filesystem behind
// them, matching what the kernel reports for those objects.
const (
	pipefsMagic = 0x50495045 // PIPEFS_MAGIC
	sockfsMagic = 0x534F434B // SOCKFS_MAGIC
)

// writeStatfs fills the 120-byte struct statfs at addr.
func (m *Machine) writeStatfs(addr uint64, d statfsData) uint64 {
	buf := make([]byte, 120)
	put64 := func(off int, v uint64) { binary.LittleEndian.PutUint64(buf[off:], v) }
	put64(0, d.typ)   // f_type
	put64(8, d.bsize) // f_bsize
	put64(16, d.blocks)
	put64(24, d.bfree)
	put64(32, d.bavail)
	put64(40, d.files)
	put64(48, d.ffree)
	binary.LittleEndian.PutUint32(buf[56:], uint32(d.fsid[0]))
	binary.LittleEndian.PutUint32(buf[60:], uint32(d.fsid[1]))
	put64(64, d.namelen)
	put64(72, d.frsize)
	put64(80, d.flags)
	// f_spare[4] at 88..120 stays zero.
	if err := m.Mem.WriteBytes(addr, buf); err != nil {
		return efault
	}
	return 0
}

// statfs serves syscall 43: statfs(path, buf). The path resolves
// through the same translation as openat and newfstatat, so a
// guest root applies here too, and the host call reports the
// kernel's errors itself (ENOENT for a missing path, ENOTDIR
// when a prefix component is not a directory).
func (m *Machine) statfs(pathAddr, bufAddr uint64) uint64 {
	path, err := m.readGuestString(pathAddr)
	if err != nil {
		return efault
	}
	hostPath, _, ret := m.translatePath(atFDCWD, path, true)
	if ret != 0 {
		return ret
	}
	d, err := hostStatfsPath(hostPath)
	if err != nil {
		return errnoRet(err)
	}
	return m.writeStatfs(bufAddr, d)
}

// fstatfs serves syscall 44: fstatfs(fd, buf). A descriptor for a
// host file reports that file's filesystem. The synthetic
// descriptions have no filesystem behind them; like the kernel
// they still answer, with the object's own filesystem magic and
// zero counts (a pipe has no blocks to count, a socket none
// either).
func (m *Machine) fstatfs(fd, bufAddr uint64) uint64 {
	d := m.desc(fd)
	if d == nil {
		return ebadf
	}
	if d.kind == descFile {
		data, err := hostStatfsFd(d.file)
		if err != nil {
			return errnoRet(err)
		}
		return m.writeStatfs(bufAddr, data)
	}
	data := statfsData{bsize: 4096, namelen: 255, frsize: 4096}
	switch {
	case d.pipe != nil:
		data.typ = pipefsMagic
	case d.kind == descSocket:
		data.typ = sockfsMagic
	}
	return m.writeStatfs(bufAddr, data)
}
