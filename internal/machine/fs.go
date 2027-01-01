package machine

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"syscall"
	"time"
)

// The guest filesystem is, for now, the host filesystem: guest paths
// are passed through to the host, the same interim arrangement the
// PT_INTERP lookup uses. A guest root directory can be layered on
// later by rewriting paths in openat/newfstatat.
//
// Descriptors refer to open file descriptions, as on Linux: dup and
// dup3 install another descriptor for the same description, so the
// two share one file offset. A description is the guest's stdin (a
// caller-supplied buffer), the guest's output (fds 1 and 2 at start),
// or a real host file. Descriptors 0, 1 and 2 start as stdin, output
// and output; a guest can replace them with dup3, which is how
// BusyBox gzip puts its input file on stdin.
//
// Syscall numbers and constants follow the asm-generic ABI used by
// RISC-V Linux: dup=23, dup3=24, fcntl=25, unlinkat=35, openat=56,
// close=57, pipe2=59, getdents64=61, lseek=62, newfstatat=79,
// fstat=80, AT_FDCWD=-100, struct stat is the 128-byte asm-generic
// layout.

const (
	enoent  = ^uint64(1)  // -2
	eio     = ^uint64(4)  // -5
	eacces  = ^uint64(12) // -13
	enotdir = ^uint64(19) // -20
	eisdir  = ^uint64(20) // -21
	espipe  = ^uint64(28) // -29
)

const atFDCWD = ^uint64(99) // -100

// open flags (asm-generic fcntl.h).
const (
	oCreat     = 0x40
	oExcl      = 0x80
	oTrunc     = 0x200
	oAppend    = 0x400
	oDirectory = 0x10000
	oNoFollow  = 0x20000
)

// errnoRet converts a host error to the negative-errno value a guest
// sees in a0. Host errnos mostly match the asm-generic numbering.
func errnoRet(err error) uint64 {
	var errno syscall.Errno
	if errors.As(err, &errno) && errno != 0 {
		return ^uint64(uint64(errno) - 1)
	}
	return eio
}

// readGuestString reads a NUL-terminated string from guest memory.
func (m *Machine) readGuestString(addr uint64) (string, error) {
	var buf []byte
	for i := uint64(0); i < 4096; i++ {
		b, err := m.Mem.ReadUint8(addr + i)
		if err != nil {
			return "", err
		}
		if b == 0 {
			return string(buf), nil
		}
		buf = append(buf, b)
	}
	return "", errors.New("guest string too long")
}

type descKind int

const (
	descStdin descKind = iota
	descOutput
	descFile
	descPipeRead
	descPipeWrite
	descSocket
)

// pipeState is the shared buffer behind a pair of pipe descriptions.
// Execution is sequential (a forked child runs to completion before
// its parent resumes), so the buffer never needs to block a writer:
// everything a producer writes is buffered until a reader drains it.
// readers and writers count the open descriptions for each end; a
// read on an empty buffer whose writers are all gone is EOF.
type pipeState struct {
	data    []byte
	readers int
	writers int
}

// fileDesc is one open file description: the thing descriptors
// refer to.
type fileDesc struct {
	kind descKind
	name string   // descStdin/descOutput: label fstat reports
	file *os.File // descFile only
	acc  int      // descFile only: open access mode, flags&0x3 (0=RDONLY, 1=WRONLY, 2=RDWR)
	// guestPath is the resolved guest-absolute path this
	// description was opened at (root mode only); a directory
	// descriptor's relative opens and fchdir resolve against it.
	guestPath string
	refs      int          // descriptors referring to this description
	pos       uint64       // descStdin only: read offset into Machine.Stdin
	pipe      *pipeState   // descPipeRead/descPipeWrite only
	sock      *socketState // descSocket only

	// Directory snapshot for getdents64, taken lazily on the first
	// call: the entries in host order, with "." and ".." first, as
	// the kernel presents them. dirPos is the index of the next
	// entry to hand out; it is also the d_off cookie space, so
	// lseek on the descriptor seeks by entry index.
	dirEntries []dirEnt
	dirPos     int
}

// dirEnt is one cached directory entry for getdents64.
type dirEnt struct {
	ino  uint64
	typ  byte // DT_* value
	name string
}

func (m *Machine) fdsInit() {
	if m.fds == nil {
		m.fds = map[uint64]*fileDesc{
			0: {kind: descStdin, name: "stdin", refs: 1},
			1: {kind: descOutput, name: "stdout", refs: 1},
			2: {kind: descOutput, name: "stderr", refs: 1},
		}
	}
}

// desc returns the description behind fd, or nil if it is not open.
func (m *Machine) desc(fd uint64) *fileDesc {
	m.fdsInit()
	return m.fds[fd]
}

// openat opens a host file for the guest and returns its descriptor.
func (m *Machine) openat(dirfd, pathAddr, flags, mode uint64) uint64 {
	path, err := m.readGuestString(pathAddr)
	if err != nil {
		return efault
	}
	hostPath, resolved, ret := m.translatePath(dirfd, path, flags&oNoFollow == 0)
	if ret != 0 {
		return ret
	}
	path = hostPath
	var osFlags int
	switch flags & 0x3 {
	case 0:
		osFlags = os.O_RDONLY
	case 1:
		osFlags = os.O_WRONLY
	case 2:
		osFlags = os.O_RDWR
	default:
		return einval
	}
	if flags&oCreat != 0 {
		osFlags |= os.O_CREATE
	}
	if flags&oExcl != 0 {
		osFlags |= os.O_EXCL
	}
	if flags&oTrunc != 0 {
		osFlags |= os.O_TRUNC
	}
	if flags&oAppend != 0 {
		osFlags |= os.O_APPEND
	}
	if flags&oDirectory != 0 {
		osFlags |= syscall.O_DIRECTORY
	}
	if flags&oNoFollow != 0 {
		if hostNoFollow == 0 {
			// The host has no O_NOFOLLOW (WebAssembly): refuse
			// rather than silently follow a symlink the guest
			// asked not to follow.
			return enosys
		}
		osFlags |= hostNoFollow
	}
	perm := m.createMode(mode)
	// With O_CREAT the mode only takes effect when the open
	// creates the file, so record whether the target already
	// exists (following a final symlink, as the open does): an
	// existing file keeps its mode, a created one gets perm.
	created := false
	if flags&oCreat != 0 {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			created = true
		}
	}
	f, err := os.OpenFile(path, osFlags, os.FileMode(perm))
	if err != nil {
		return errnoRet(err)
	}
	if created {
		// The host applied its own process umask on top of perm;
		// set the exact guest result, as the guest kernel would
		// have created it. Execution is sequential, so nothing
		// could have created the file between the check and the
		// open except the open itself.
		if err := f.Chmod(os.FileMode(perm)); err != nil {
			f.Close()
			return errnoRet(err)
		}
	}
	m.fdsInit()
	fd := uint64(3)
	for m.fds[fd] != nil {
		fd++
	}
	m.fds[fd] = &fileDesc{kind: descFile, file: f, refs: 1, guestPath: resolved, acc: int(flags & 0x3)}
	return fd
}

// retain records one more descriptor referring to d, keeping the
// pipe end counts in step.
func (d *fileDesc) retain() {
	d.refs++
	if d.pipe != nil {
		if d.kind == descPipeWrite {
			d.pipe.writers++
		} else {
			d.pipe.readers++
		}
	}
}

// release drops one descriptor's reference to d, closing the host
// file when the last descriptor for a file description goes away.
func (d *fileDesc) release() {
	d.refs--
	if d.pipe != nil {
		if d.kind == descPipeWrite {
			d.pipe.writers--
		} else {
			d.pipe.readers--
		}
	}
	if d.kind == descFile && d.refs == 0 {
		d.file.Close()
	}
	if d.kind == descSocket && d.refs == 0 {
		syscall.Close(d.sock.fd)
	}
}

func (m *Machine) closeFd(fd uint64) uint64 {
	d := m.desc(fd)
	if d == nil {
		return ebadf
	}
	delete(m.fds, fd)
	d.release()
	return 0
}

// fcntl implements the descriptor operations a shell needs:
// F_DUPFD and F_DUPFD_CLOEXEC (duplicate to the lowest free
// descriptor at or above arg — ash moves redirection descriptors
// above fd 9 with this), and the flag queries, which report and
// accept flags rish does not model yet (close-on-exec is tracked
// nowhere; execve keeps every descriptor).
func (m *Machine) fcntl(fd, cmd, arg uint64) uint64 {
	const (
		fDupfd        = 0
		fGetfd        = 1
		fSetfd        = 2
		fGetfl        = 3
		fSetfl        = 4
		fDupfdCloexec = 1030
	)
	switch cmd {
	case fDupfd, fDupfdCloexec:
		d := m.desc(fd)
		if d == nil {
			return ebadf
		}
		m.fdsInit()
		newfd := arg
		for m.fds[newfd] != nil {
			newfd++
		}
		m.fds[newfd] = d
		d.retain()
		return newfd
	case fGetfd, fGetfl:
		if m.desc(fd) == nil {
			return ebadf
		}
		return 0
	case fSetfd, fSetfl:
		if m.desc(fd) == nil {
			return ebadf
		}
		return 0
	}
	return einval
}

// pipe2 creates a pipe: an in-memory buffer with a read and a write
// description, installed on the two lowest free descriptors, whose
// numbers are written to the guest's int pipefd[2] at addr.
func (m *Machine) pipe2(addr, flags uint64) uint64 {
	p := &pipeState{}
	rd := &fileDesc{kind: descPipeRead, name: "pipe", pipe: p, refs: 1}
	wd := &fileDesc{kind: descPipeWrite, name: "pipe", pipe: p, refs: 1}
	p.readers, p.writers = 1, 1
	m.fdsInit()
	var fds [2]uint64
	n := 0
	for fd := uint64(0); n < 2; fd++ {
		if m.fds[fd] == nil {
			fds[n] = fd
			n++
		}
	}
	m.fds[fds[0]] = rd
	m.fds[fds[1]] = wd
	var buf [8]byte
	binary.LittleEndian.PutUint32(buf[0:], uint32(fds[0]))
	binary.LittleEndian.PutUint32(buf[4:], uint32(fds[1]))
	if err := m.Mem.WriteBytes(addr, buf[:]); err != nil {
		return efault
	}
	return 0
}

// unlinkat removes a name from the host filesystem; with
// AT_REMOVEDIR it removes an empty directory instead, like rmdir.
func (m *Machine) unlinkat(dirfd, pathAddr, flags uint64) uint64 {
	const atRemovedir = 0x200
	path, err := m.readGuestString(pathAddr)
	if err != nil {
		return efault
	}
	hostPath, _, ret := m.translatePath(dirfd, path, false)
	if ret != 0 {
		return ret
	}
	path = hostPath
	if flags&atRemovedir != 0 {
		err = syscall.Rmdir(path)
	} else {
		err = syscall.Unlink(path)
	}
	if err != nil {
		return errnoRet(err)
	}
	return 0
}

// dupFd implements dup: the lowest free descriptor for the same
// description as old.
func (m *Machine) dupFd(old uint64) uint64 {
	d := m.desc(old)
	if d == nil {
		return ebadf
	}
	fd := uint64(0)
	for m.fds[fd] != nil {
		fd++
	}
	m.fds[fd] = d
	d.retain()
	return fd
}

// dup3 implements dup3: old's description installed on newfd,
// closing newfd first if it was open. musl's dup2 lowers to this.
func (m *Machine) dup3(old, newfd, flags uint64) uint64 {
	const oCloexec = 0x80000
	if flags&^oCloexec != 0 {
		return einval
	}
	d := m.desc(old)
	if d == nil {
		return ebadf
	}
	if old == newfd {
		return einval // dup3, unlike dup2, fails when old == new
	}
	if m.fds[newfd] != nil {
		m.closeFd(newfd) // cannot fail: the descriptor is open
	}
	m.fds[newfd] = d
	d.retain()
	return newfd
}

func (m *Machine) lseek(fd, offset, whence uint64) uint64 {
	d := m.desc(fd)
	if d == nil {
		return ebadf
	}
	if d.kind != descFile {
		return espipe
	}
	if d.dirEntries != nil {
		// A directory with a getdents64 snapshot seeks by entry
		// index, the same space its d_off cookies use: this is
		// what rewinddir relies on.
		var pos int
		switch whence {
		case 0: // SEEK_SET
			pos = int(int64(offset))
		case 1: // SEEK_CUR
			pos = d.dirPos + int(int64(offset))
		default:
			return einval
		}
		if pos < 0 || pos > len(d.dirEntries) {
			return einval
		}
		d.dirPos = pos
		return uint64(pos)
	}
	pos, err := d.file.Seek(int64(offset), int(whence))
	if err != nil {
		return errnoRet(err)
	}
	return uint64(pos)
}

// d_type values for struct linux_dirent64 (the kernel's DT_*
// constants).
const (
	dtUnknown = 0
	dtFifo    = 1
	dtChr     = 2
	dtDir     = 4
	dtBlk     = 6
	dtReg     = 8
	dtLnk     = 10
	dtSock    = 12
)

// direntType converts a host file mode to a DT_* value.
func direntType(mode os.FileMode) byte {
	switch {
	case mode.IsDir():
		return dtDir
	case mode&os.ModeSymlink != 0:
		return dtLnk
	case mode&os.ModeCharDevice != 0:
		return dtChr
	case mode&os.ModeDevice != 0:
		return dtBlk
	case mode&os.ModeNamedPipe != 0:
		return dtFifo
	case mode&os.ModeSocket != 0:
		return dtSock
	case mode.IsRegular():
		return dtReg
	}
	return dtUnknown
}

// hostIno returns the host inode number behind info, or 1 when the
// host does not expose one.
func hostIno(info os.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Ino != 0 {
		return st.Ino
	}
	return 1
}

// loadDir snapshots the directory behind d into d.dirEntries,
// synthesizing the "." and ".." entries the kernel's filesystems
// return but host directory listings omit.
func (m *Machine) loadDir(d *fileDesc) uint64 {
	info, err := d.file.Stat()
	if err != nil {
		return errnoRet(err)
	}
	if !info.IsDir() {
		return enotdir
	}
	infos, err := d.file.Readdir(-1)
	if err != nil {
		return errnoRet(err)
	}
	parentIno := hostIno(info)
	if parent, err := os.Stat(d.file.Name() + "/.."); err == nil {
		parentIno = hostIno(parent)
	}
	entries := []dirEnt{
		{ino: hostIno(info), typ: dtDir, name: "."},
		{ino: parentIno, typ: dtDir, name: ".."},
	}
	for _, fi := range infos {
		entries = append(entries, dirEnt{
			ino:  hostIno(fi),
			typ:  direntType(fi.Mode()),
			name: fi.Name(),
		})
	}
	d.dirEntries = entries
	d.dirPos = 0
	return 0
}

// getdents64 fills buf with struct linux_dirent64 records:
// d_ino (u64), d_off (i64), d_reclen (u16), d_type (u8), then the
// NUL-terminated name, with d_reclen covering the whole record
// padded up to a multiple of 8 (19-byte header + name + NUL).
// d_off is the index of the next entry, the cookie a later lseek
// on the descriptor resumes from. A buffer too small for the next
// entry is EINVAL, a non-directory is ENOTDIR, and the end of the
// directory returns 0, all as the kernel does.
func (m *Machine) getdents64(fd, buf, count uint64) uint64 {
	d := m.desc(fd)
	if d == nil {
		return ebadf
	}
	if d.kind != descFile {
		return enotdir
	}
	if d.dirEntries == nil {
		if ret := m.loadDir(d); ret != 0 {
			return ret
		}
	}
	var out []byte
	pos := d.dirPos
	for pos < len(d.dirEntries) {
		e := d.dirEntries[pos]
		reclen := (19 + len(e.name) + 1 + 7) &^ 7
		if uint64(len(out))+uint64(reclen) > count {
			break
		}
		rec := make([]byte, reclen)
		binary.LittleEndian.PutUint64(rec[0:], e.ino)
		binary.LittleEndian.PutUint64(rec[8:], uint64(pos+1))
		binary.LittleEndian.PutUint16(rec[16:], uint16(reclen))
		rec[18] = e.typ
		copy(rec[19:], e.name)
		out = append(out, rec...)
		pos++
	}
	if len(out) == 0 {
		if pos < len(d.dirEntries) {
			return einval // the next entry does not fit in count
		}
		return 0 // end of directory
	}
	if err := m.Mem.WriteBytes(buf, out); err != nil {
		return efault
	}
	d.dirPos = pos
	return uint64(len(out))
}

// readFd reads up to count bytes from fd into guest memory at buf.
// Short reads are returned as-is, as the kernel allows.
func (m *Machine) readFd(fd, buf, count uint64) uint64 {
	d := m.desc(fd)
	if d == nil || d.kind == descOutput || d.kind == descPipeWrite {
		return ebadf
	}
	if d.kind == descPipeRead {
		p := d.pipe
		if len(p.data) == 0 {
			// No other process can run while this one does, so an
			// empty pipe can never fill: EOF is the only answer
			// that cannot deadlock the guest. This is exact once
			// every writer has closed, and the sequential fork
			// model guarantees producers have already finished.
			return 0
		}
		n := count
		if uint64(len(p.data)) < n {
			n = uint64(len(p.data))
		}
		if err := m.Mem.WriteBytes(buf, p.data[:n]); err != nil {
			return efault
		}
		p.data = p.data[n:]
		return n
	}
	if d.kind == descSocket {
		chunk := count
		if chunk > 1<<20 {
			chunk = 1 << 20
		}
		tmp := make([]byte, chunk)
		for {
			n, err := syscall.Read(d.sock.fd, tmp)
			if err == syscall.EINTR {
				continue
			}
			if n > 0 {
				if werr := m.Mem.WriteBytes(buf, tmp[:n]); werr != nil {
					return efault
				}
				return uint64(n)
			}
			if err != nil {
				return errnoRet(err)
			}
			return 0
		}
	}
	if d.kind == descStdin {
		if m.Terminal {
			// The terminal's line discipline cooks the
			// input first (see tty.go).
			return m.readTTY(fd, d, buf, count)
		}
		n := uint64(len(m.Stdin)) - d.pos
		if count < n {
			n = count
		}
		if n == 0 {
			return 0
		}
		if err := m.Mem.WriteBytes(buf, m.Stdin[d.pos:d.pos+n]); err != nil {
			return efault
		}
		d.pos += n
		return n
	}
	chunk := count
	if chunk > 1<<20 {
		chunk = 1 << 20
	}
	tmp := make([]byte, chunk)
	n, err := d.file.Read(tmp)
	if n > 0 {
		if werr := m.Mem.WriteBytes(buf, tmp[:n]); werr != nil {
			return efault
		}
		return uint64(n)
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return errnoRet(err)
	}
	return 0
}

const epipe = ^uint64(31) // -32

// pread implements pread64 (RISC-V 67): a read at an explicit
// offset that leaves the descriptor's position alone. Only host
// files have a position to read at; anything else is ESPIPE, as on
// Linux. The offset arrives split across a3 (low) and a4 (high)
// and is signed.
func (m *Machine) pread(fd, buf, count, posLo, posHi uint64) uint64 {
	d := m.desc(fd)
	if d == nil || d.kind == descOutput || d.kind == descPipeWrite {
		return ebadf
	}
	pos := int64(posLo | posHi<<32)
	if pos < 0 {
		return einval
	}
	if d.kind != descFile {
		return espipe
	}
	tmp := make([]byte, count)
	n, err := d.file.ReadAt(tmp, pos)
	if n > 0 {
		if err := m.Mem.WriteBytes(buf, tmp[:n]); err != nil {
			return efault
		}
		return uint64(n)
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return errnoRet(err)
	}
	return 0
}

// pwrite implements pwrite64 (RISC-V 68), pread's mirror: a write
// at an explicit offset that leaves the descriptor's position
// alone. A descriptor not open for writing is EBADF, as on Linux.
func (m *Machine) pwrite(fd, buf, count, posLo, posHi uint64) uint64 {
	d := m.desc(fd)
	if d == nil || d.kind == descStdin || d.kind == descPipeRead {
		return ebadf
	}
	pos := int64(posLo | posHi<<32)
	if pos < 0 {
		return einval
	}
	if d.kind != descFile {
		return espipe
	}
	if d.acc == 0 {
		return ebadf // not open for writing
	}
	tmp := make([]byte, count)
	if err := m.Mem.ReadBytes(buf, tmp); err != nil {
		return efault
	}
	n, err := d.file.WriteAt(tmp, pos)
	if n > 0 {
		return uint64(n)
	}
	if err != nil {
		return errnoRet(err)
	}
	return 0
}

// writeFd writes count bytes from guest memory at buf to fd.
func (m *Machine) writeFd(fd, buf, count uint64) uint64 {
	d := m.desc(fd)
	if d == nil || d.kind == descStdin || d.kind == descPipeRead {
		return ebadf
	}
	if d.kind == descPipeWrite {
		if d.pipe.readers == 0 {
			return epipe
		}
		tmp := make([]byte, count)
		if err := m.Mem.ReadBytes(buf, tmp); err != nil {
			return efault
		}
		d.pipe.data = append(d.pipe.data, tmp...)
		return count
	}
	if d.kind == descSocket {
		tmp := make([]byte, count)
		if err := m.Mem.ReadBytes(buf, tmp); err != nil {
			return efault
		}
		var total int
		for total < len(tmp) {
			n, err := syscall.Write(d.sock.fd, tmp[total:])
			if err == syscall.EINTR {
				continue
			}
			if err != nil {
				return errnoRet(err)
			}
			total += n
		}
		return uint64(total)
	}
	var total uint64
	for total < count {
		chunk := count - total
		if chunk > 1<<16 {
			chunk = 1 << 16
		}
		tmp := make([]byte, chunk)
		if err := m.Mem.ReadBytes(buf+total, tmp); err != nil {
			return efault
		}
		if d.kind == descOutput {
			if m.Terminal {
				// Output post-processing and flow
				// control (see tty.go); the count the
				// guest is told is its own byte count,
				// not the expanded or held one.
				m.ttyEmit(m.tty(), tmp)
			} else {
				m.Output = append(m.Output, tmp...)
			}
		} else {
			n, err := d.file.Write(tmp)
			total += uint64(n)
			if err != nil {
				return errnoRet(err)
			}
			continue
		}
		total += chunk
	}
	return total
}

// readvFd scatters a read across the guest iovecs at iov.
func (m *Machine) readvFd(fd, iov, iovcnt uint64) uint64 {
	if d := m.desc(fd); d == nil || d.kind == descOutput {
		return ebadf
	}
	var total uint64
	for i := uint64(0); i < iovcnt; i++ {
		base, err := m.Mem.ReadUint64(iov + i*16)
		if err != nil {
			return efault
		}
		length, err := m.Mem.ReadUint64(iov + i*16 + 8)
		if err != nil {
			return efault
		}
		for length > 0 {
			n := m.readFd(fd, base, length)
			if int64(n) < 0 {
				if total > 0 {
					return total
				}
				return n
			}
			if n == 0 {
				return total // EOF
			}
			base += n
			length -= n
			total += n
		}
	}
	return total
}

// writevFd gathers a write from the guest iovecs at iov. It replaces
// the stdout-only writev the machine started with.
func (m *Machine) writevFd(fd, iov, iovcnt uint64) uint64 {
	if d := m.desc(fd); d == nil || d.kind == descStdin {
		return ebadf
	}
	var total uint64
	for i := uint64(0); i < iovcnt; i++ {
		base, err := m.Mem.ReadUint64(iov + i*16)
		if err != nil {
			return efault
		}
		length, err := m.Mem.ReadUint64(iov + i*16 + 8)
		if err != nil {
			return efault
		}
		if length == 0 {
			continue
		}
		n := m.writeFd(fd, base, length)
		if int64(n) < 0 {
			if total > 0 {
				return total
			}
			return n
		}
		total += n
		if n < length {
			break // short write
		}
	}
	return total
}

// guestMode converts an os.FileInfo mode to a Linux st_mode value.
func guestMode(info os.FileInfo) uint32 {
	mode := info.Mode()
	var out uint32
	switch {
	case mode.IsDir():
		out = 0o040000 // S_IFDIR
	case mode&os.ModeSymlink != 0:
		out = 0o120000 // S_IFLNK
	case mode&os.ModeCharDevice != 0:
		out = 0o020000 // S_IFCHR
	case mode&os.ModeDevice != 0:
		out = 0o060000 // S_IFBLK
	case mode&os.ModeNamedPipe != 0:
		out = 0o010000 // S_IFIFO
	case mode&os.ModeSocket != 0:
		out = 0o140000 // S_IFSOCK
	default:
		out = 0o100000 // S_IFREG
	}
	out |= uint32(mode.Perm())
	if mode&os.ModeSetuid != 0 {
		out |= 0o4000
	}
	if mode&os.ModeSetgid != 0 {
		out |= 0o2000
	}
	if mode&os.ModeSticky != 0 {
		out |= 0o1000
	}
	return out
}

// statExtra carries the host stat fields the os.FileInfo interface
// does not expose, extracted per host platform by hostStat (see
// stat_linux.go and its siblings).
type statExtra struct {
	dev     uint64
	ino     uint64
	rdev    uint64
	nlink   uint64
	blksize int64
	blocks  int64
	atime   time.Time
	ctime   time.Time
}

// writeStat fills the 128-byte asm-generic struct stat at addr.
// The identity fields come from the host file behind info: st_dev,
// st_ino and st_rdev are the host's values, so two names for one
// file (a hard link, or the same file opened twice) agree with
// each other and with the d_ino getdents64 reports, a device file
// carries its device number in st_rdev, and st_nlink counts the
// file's hard links. st_atime and st_ctime are the host's times
// too. The synthetic infos (standard streams, pipes, sockets)
// carry no host stat structure, so they keep the defaults: inode
// 1, one link, no device. st_uid/st_gid stay the guest's 1000:
// the guest's identity is rish's to choose, not the host
// process's.
func (m *Machine) writeStat(addr uint64, info os.FileInfo) uint64 {
	buf := make([]byte, 128)
	put64 := func(off int, v uint64) { binary.LittleEndian.PutUint64(buf[off:], v) }
	put32 := func(off int, v uint32) { binary.LittleEndian.PutUint32(buf[off:], v) }
	size := info.Size()
	mtime := info.ModTime()
	atime, ctime := mtime, mtime
	ino, nlink := uint64(1), uint64(1)
	blksize, blocks := int64(4096), (size+511)/512
	if info.IsDir() {
		blocks = 0
	}
	if ex, ok := hostStat(info); ok {
		put64(0, ex.dev) // st_dev
		ino, nlink = ex.ino, ex.nlink
		put64(32, ex.rdev) // st_rdev
		if ex.blksize > 0 {
			blksize = ex.blksize
		}
		blocks = ex.blocks
		atime, ctime = ex.atime, ex.ctime
	}
	put64(8, ino) // st_ino
	put32(16, guestMode(info))
	put32(20, uint32(nlink)) // st_nlink
	put32(24, 1000)
	put32(28, 1000)
	put64(48, uint64(size)) // st_size
	put32(56, uint32(blksize))
	put64(64, uint64(blocks)) // st_blocks, in 512-byte units
	put64(72, uint64(atime.Unix()))
	put64(80, uint64(atime.Nanosecond()))
	put64(88, uint64(mtime.Unix()))
	put64(96, uint64(mtime.Nanosecond()))
	put64(104, uint64(ctime.Unix()))
	put64(112, uint64(ctime.Nanosecond()))
	if err := m.Mem.WriteBytes(addr, buf); err != nil {
		return efault
	}
	return 0
}

// stdInfo fabricates FileInfo-shaped stat data for a standard stream:
// a character device with no size, which is what a pipe or terminal
// looks like to fstat.
type stdInfo struct{ name string }

func (s stdInfo) Name() string       { return s.name }
func (s stdInfo) Size() int64        { return 0 }
func (s stdInfo) Mode() os.FileMode  { return os.ModeCharDevice | 0o600 }
func (s stdInfo) ModTime() time.Time { return time.Time{} }
func (s stdInfo) IsDir() bool        { return false }
func (s stdInfo) Sys() any           { return nil }

// pipeInfo is stdInfo for a pipe end: a FIFO with no size.
type pipeInfo struct{ name string }

func (s pipeInfo) Name() string       { return s.name }
func (s pipeInfo) Size() int64        { return 0 }
func (s pipeInfo) Mode() os.FileMode  { return os.ModeNamedPipe | 0o600 }
func (s pipeInfo) ModTime() time.Time { return time.Time{} }
func (s pipeInfo) IsDir() bool        { return false }
func (s pipeInfo) Sys() any           { return nil }

// sockInfo is stdInfo for a socket: S_IFSOCK with no size.
type sockInfo struct{ name string }

func (s sockInfo) Name() string       { return s.name }
func (s sockInfo) Size() int64        { return 0 }
func (s sockInfo) Mode() os.FileMode  { return os.ModeSocket | 0o600 }
func (s sockInfo) ModTime() time.Time { return time.Time{} }
func (s sockInfo) IsDir() bool        { return false }
func (s sockInfo) Sys() any           { return nil }

func (m *Machine) fstat(fd, bufAddr uint64) uint64 {
	d := m.desc(fd)
	if d == nil {
		return ebadf
	}
	if d.kind == descSocket {
		return m.writeStat(bufAddr, sockInfo{d.name})
	}
	if d.pipe != nil {
		return m.writeStat(bufAddr, pipeInfo{d.name})
	}
	if d.kind != descFile {
		return m.writeStat(bufAddr, stdInfo{d.name})
	}
	info, err := d.file.Stat()
	if err != nil {
		return errnoRet(err)
	}
	return m.writeStat(bufAddr, info)
}

// newfstatat stats a path (or, with AT_EMPTY_PATH, a descriptor).
func (m *Machine) newfstatat(dirfd, pathAddr, bufAddr, flags uint64) uint64 {
	const atSymlinkNoFollow = 0x100
	const atEmptyPath = 0x1000
	path, err := m.readGuestString(pathAddr)
	if err != nil {
		return efault
	}
	if path == "" && flags&atEmptyPath != 0 {
		return m.fstat(dirfd, bufAddr)
	}
	hostPath, _, ret := m.translatePath(dirfd, path, flags&atSymlinkNoFollow == 0)
	if ret != 0 {
		return ret
	}
	path = hostPath
	var info os.FileInfo
	if flags&atSymlinkNoFollow != 0 {
		info, err = os.Lstat(path)
	} else {
		info, err = os.Stat(path)
	}
	if err != nil {
		return errnoRet(err)
	}
	return m.writeStat(bufAddr, info)
}
