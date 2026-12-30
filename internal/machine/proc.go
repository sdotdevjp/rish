package machine

import (
	"encoding/binary"
	"os"
	"path/filepath"

	"github.com/sdotdevjp/rish/internal/cpu"
	"github.com/sdotdevjp/rish/internal/elf"
	"github.com/sdotdevjp/rish/internal/memory"
)

// Process syscalls: getcwd, clone, execve and wait4, following the
// RISC-V (asm-generic) ABI: getcwd=17, clone=220, execve=221,
// wait4=260. clone's argument order on RISC-V is flags, stack,
// parent_tidptr, tls, child_tidptr.
//
// There is only ever one running process. clone runs the child to
// completion before the parent resumes: the parent's CPU state,
// memory and descriptor table are snapshotted, the child runs on its
// own copies (descriptions are shared and refcounted, as on Linux),
// and when the child exits its descriptors are released, a zombie
// exit status is recorded for wait4, and the parent's state is
// restored with the child pid as clone's return value. A successful
// execve inside the child simply replaces the child's image, exactly
// as it would on Linux; the parent's snapshot is unaffected.
//
// The model has two deliberate approximations. A vfork child's
// pre-exec memory writes are not visible to the parent (the child
// gets a copy, not the shared page), which is safe for the shell's
// fork-then-exec pattern. And a read on an empty pipe returns EOF
// instead of blocking: no other process can run while the reader
// does, so the pipe could never fill — producers have always already
// run to completion and closed their end by the time a consumer
// reads.

const (
	echild  = ^uint64(9)  // -10
	enoexec = ^uint64(7)  // -8
	erange  = ^uint64(33) // -34
)

// clone flag bits (include/uapi/linux/sched.h).
const (
	cloneVM            = 0x100
	cloneFS            = 0x200
	cloneFiles         = 0x400
	cloneSighand       = 0x800
	cloneVFork         = 0x4000
	cloneSetTLS        = 0x80000
	cloneParentSettid  = 0x100000
	cloneChildCleartid = 0x200000
	cloneChildSettid   = 0x1000000
)

// cloneSupported is every flag bit this implementation can honour.
// Threads (CLONE_THREAD and friends), namespaces and CLONE_PARENT
// are rejected with EINVAL.
const cloneSupported = cloneVM | cloneFS | cloneFiles | cloneSighand |
	cloneVFork | cloneSetTLS | cloneParentSettid | cloneChildCleartid |
	cloneChildSettid

// chdir changes the working directory. In root mode it records
// the resolved guest path and never touches the host's cwd;
// otherwise the guest filesystem is the host filesystem, so the
// guest's cwd is the host's.
func (m *Machine) chdir(pathAddr uint64) uint64 {
	path, err := m.readGuestString(pathAddr)
	if err != nil {
		return efault
	}
	hostPath, resolved, ret := m.translatePath(atFDCWD, path, true)
	if ret != 0 {
		return ret
	}
	info, err := os.Stat(hostPath)
	if err != nil {
		return errnoRet(err)
	}
	if !info.IsDir() {
		return enotdir
	}
	if m.Root != "" {
		m.cwd = resolved
		return 0
	}
	if err := os.Chdir(hostPath); err != nil {
		return errnoRet(err)
	}
	return 0
}

// fchdir is chdir through a directory descriptor.
func (m *Machine) fchdir(fd uint64) uint64 {
	d := m.desc(fd)
	if d == nil {
		return ebadf
	}
	if d.kind != descFile {
		return enotdir
	}
	if m.Root != "" {
		if d.guestPath == "" {
			return ebadf
		}
		m.cwd = d.guestPath
		return 0
	}
	if err := os.Chdir(d.file.Name()); err != nil {
		return errnoRet(err)
	}
	return 0
}

// getcwd copies the working directory into the guest buffer: the
// guest path in root mode, the host working directory otherwise.
func (m *Machine) getcwd(buf, size uint64) uint64 {
	cwd := m.guestCwdPath()
	var err error
	if m.Root == "" {
		cwd, err = os.Getwd()
		if err != nil {
			return eio
		}
	}
	if uint64(len(cwd)+1) > size {
		return erange
	}
	if err := m.Mem.WriteBytes(buf, append([]byte(cwd), 0)); err != nil {
		return efault
	}
	return uint64(len(cwd) + 1)
}

// clone implements fork and vfork by running the child to
// completion; see the package comment above for the model.
func (m *Machine) clone(flags, stack, ptid, tls, ctid uint64) uint64 {
	cf := flags &^ 0xff // the low byte is the exit signal, e.g. SIGCHLD
	if cf&^cloneSupported != 0 {
		return einval
	}
	m.pidVal()
	m.fdsInit()

	// CLONE_PARENT_SETTID writes the child tid into the parent's
	// memory before the parent returns; doing it before the
	// snapshot puts it in both images, which is harmless.
	childPid := m.nextPid
	if cf&cloneParentSettid != 0 && ptid != 0 {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], uint32(childPid))
		if err := m.Mem.WriteBytes(ptid, b[:]); err != nil {
			return efault
		}
	}

	// Snapshot the parent.
	savedCPU := *m.CPU
	savedMem := m.Mem.Snapshot()
	savedFds := m.fds
	savedBrk, savedBrkBase, savedMmap := m.brk, m.brkBase, m.mmapNext
	savedFree := append([]mapRange(nil), m.mmapFree...)
	savedPid, savedChildren := m.pid, m.liveChildren
	m.identityInit()
	savedIdentity := [4]uint64{m.ppid, m.pgid, m.sid, m.umask}
	savedAffinity := m.affinity // the child inherits it (see affinity.go)
	savedCwd := m.cwd
	savedSigMask, savedExitSig := m.sigMask, m.exitSig
	savedSigPending, savedPendingFrom := m.sigPending, m.sigPendingFrom
	// The child inherits the parent's mapping records on its own
	// copy of the list; the records themselves are shared, so a
	// child that munmaps an inherited mapping releases the parent's
	// reference too — an approximation in the same spirit as the
	// vfork one above, and harmless while the parent's descriptor
	// keeps the description alive.
	savedMappings := m.mappings
	m.mappings = append([]*fileMapping(nil), savedMappings...)

	// The child's descriptor table is a copy of the parent's whose
	// entries refer to the same descriptions, as after a real fork.
	childFds := make(map[uint64]*fileDesc, len(savedFds))
	for fd, d := range savedFds {
		childFds[fd] = d
		d.retain()
	}

	m.nextPid++
	m.pid = childPid
	m.ppid = savedPid // the child's parent is the cloner; its group,
	// session and umask are inherited unchanged (see ids.go)
	m.sigPending = 0 // pending signals are not inherited by a child
	m.sigPendingFrom = [65]pendingInfo{}
	m.exitSig = 0
	m.fds = childFds
	m.liveChildren = 0
	m.ExitCode = nil
	m.CPU.SetReg(10, 0) // the child sees clone return 0
	if stack != 0 {
		m.CPU.SetReg(2, stack)
	}
	if cf&cloneSetTLS != 0 {
		m.CPU.SetReg(4, tls) // tp
	}
	if cf&cloneChildSettid != 0 && ctid != 0 {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], uint32(childPid))
		m.Mem.WriteBytes(ctid, b[:]) // best effort, as in the child only
	}

	childErr := m.runLoop()

	// The child's exit status, in wait4 encoding: the exit code in
	// the high byte, or the killing signal in the low seven bits.
	var status uint64
	switch {
	case m.exitSig != 0:
		status = uint64(m.exitSig & 0x7f) // killed by this signal
	case m.ExitCode != nil:
		status = uint64(*m.ExitCode&0xff) << 8
	case childErr != nil:
		status = 11 // faulted: report as SIGSEGV
	default:
		status = 0
	}
	// Process exit releases the child's descriptors before the
	// parent can reap it — this is what lets a pipe reader see EOF
	// once its producer is done.
	for _, d := range m.fds {
		d.release()
	}
	if m.zombies == nil {
		m.zombies = map[uint64]uint64{}
	}
	m.zombies[childPid] = status

	// The mappings the child created are written back and released
	// before the parent's records (and memory) come back.
	m.releaseMappingsExcept(savedMappings)

	// Restore the parent.
	*m.CPU = savedCPU
	m.Mem.Restore(savedMem)
	m.fds = savedFds
	m.brk, m.brkBase, m.mmapNext = savedBrk, savedBrkBase, savedMmap
	m.mmapFree = savedFree
	m.pid = savedPid
	m.ppid, m.pgid, m.sid, m.umask = savedIdentity[0], savedIdentity[1], savedIdentity[2], savedIdentity[3]
	m.affinity = savedAffinity
	m.cwd = savedCwd
	m.sigMask, m.exitSig = savedSigMask, savedExitSig
	m.sigPending, m.sigPendingFrom = savedSigPending, savedPendingFrom
	m.liveChildren = savedChildren + 1
	m.ExitCode = nil
	if childErr == ErrStepLimit {
		// The child ran away with the whole step budget; the
		// parent cannot meaningfully continue either.
		m.runErr = childErr
	}
	return childPid
}

// wait4 reaps a zombie child. A matching child that has not exited
// cannot exist here — children run to completion inside clone — so
// a wait with live children but no zombie reports ECHILD rather
// than blocking a parent nothing could ever wake.
func (m *Machine) wait4(pidArg, statusAddr, options uint64) uint64 {
	var pid uint64
	var status uint64
	found := false
	if pidArg == ^uint64(0) || pidArg == 0 { // -1 or 0: any child
		for p, s := range m.zombies {
			if !found || p < pid {
				pid, status, found = p, s, true
			}
		}
	} else if s, ok := m.zombies[pidArg]; ok {
		pid, status, found = pidArg, s, true
	}
	if !found {
		return echild
	}
	if statusAddr != 0 {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], uint32(status))
		if err := m.Mem.WriteBytes(statusAddr, b[:]); err != nil {
			return efault
		}
	}
	delete(m.zombies, pid)
	m.liveChildren--
	return pid
}

// Load biases for execve, the same ones the CLI starts programs at.
const (
	execMainBase   = 0x10000
	execInterpBase = 0x200000
)

// readGuestStrings reads a NULL-terminated vector of string pointers
// (an argv or envp) from guest memory.
func (m *Machine) readGuestStrings(addr uint64) ([]string, error) {
	if addr == 0 {
		return nil, nil
	}
	var out []string
	for i := uint64(0); i < 256; i++ {
		ptr, err := m.Mem.ReadUint64(addr + i*8)
		if err != nil {
			return nil, err
		}
		if ptr == 0 {
			return out, nil
		}
		s, err := m.readGuestString(ptr)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

// isRISCVELF reports whether data starts with a RISC-V ELF header.
func isRISCVELF(data []byte) bool {
	return len(data) >= 20 && string(data[:4]) == "\x7fELF" &&
		binary.LittleEndian.Uint16(data[18:]) == elf.EMRISCV
}

// resolveExec finds the host bytes to execute for a guest path: the
// path itself when it names a RISC-V executable on the host, and
// otherwise — for /proc/self/exe and for applet paths like
// /bin/busybox.static or /bin/cat that only exist inside a guest
// rootfs — the machine's own program, whose argv the guest supplies
// (a multi-call binary picks its applet from argv[0]).
func (m *Machine) resolveExec(path string) (string, []byte, uint64) {
	hostPath := path
	if hostPath == "/proc/self/exe" && m.SelfPath != "" {
		hostPath = m.SelfPath
	}
	if m.Root != "" && hostPath != m.SelfPath {
		// Root mode: the guest path resolves inside the root,
		// following symlinks (Alpine's /bin/sh -> /bin/busybox,
		// /usr/bin/* -> /bin/busybox), with no host fallback.
		host, _, ret := m.translatePath(atFDCWD, path, true)
		if ret != 0 {
			return "", nil, ret
		}
		data, err := os.ReadFile(host)
		if err != nil {
			return "", nil, errnoRet(err)
		}
		if !isRISCVELF(data) {
			return "", nil, enoexec
		}
		return host, data, 0
	}
	data, err := os.ReadFile(hostPath)
	if err == nil && isRISCVELF(data) {
		return hostPath, data, 0
	}
	if m.SelfPath != "" && m.SelfPath != hostPath {
		if b, err2 := os.ReadFile(m.SelfPath); err2 == nil && isRISCVELF(b) {
			return m.SelfPath, b, 0
		}
	}
	if err != nil {
		return "", nil, errnoRet(err)
	}
	return "", nil, enoexec
}

// readExecInterp resolves an exec'd image's PT_INTERP path the way
// the CLI resolves the initial program's: at the exact path, or
// next to the executed program under its base name.
func (m *Machine) readExecInterp(interp, progHostPath string) ([]byte, error) {
	if m.Root != "" {
		host, err := m.HostPath(interp)
		if err != nil {
			return nil, err
		}
		return os.ReadFile(host)
	}
	if b, err := os.ReadFile(interp); err == nil {
		return b, nil
	}
	alt := filepath.Join(filepath.Dir(progHostPath), filepath.Base(interp))
	if b, err := os.ReadFile(alt); err == nil {
		return b, nil
	}
	return nil, os.ErrNotExist
}

// execve replaces the current image with the program at the guest
// path, like the kernel: a fresh address space, the same descriptor
// table, and a new initial stack built from the guest's argv and
// envp. The image is fully loaded into scratch memory first, so a
// failed execve leaves the old image running.
func (m *Machine) execve(pathAddr, argvAddr, envpAddr uint64) uint64 {
	path, err := m.readGuestString(pathAddr)
	if err != nil {
		return efault
	}
	argv, err := m.readGuestStrings(argvAddr)
	if err != nil {
		return efault
	}
	envp, err := m.readGuestStrings(envpAddr)
	if err != nil {
		return efault
	}
	hostPath, data, ret := m.resolveExec(path)
	if ret != 0 {
		return ret
	}
	mem := memory.New(int(m.Mem.Size()))
	info, err := elf.LoadAt(mem, data, execMainBase)
	if err != nil {
		return enoexec
	}
	entry := info.Entry
	var base uint64
	if info.Interp != "" {
		interpBytes, err := m.readExecInterp(info.Interp, hostPath)
		if err != nil {
			return enoent
		}
		interpInfo, err := elf.LoadAt(mem, interpBytes, execInterpBase)
		if err != nil {
			return enoexec
		}
		entry = interpInfo.Entry
		base = interpInfo.Base
	}
	sp, err := func() (uint64, error) {
		tmp := &Machine{Mem: mem}
		return tmp.SetupStackEnv(argv, envp, info.Phdr, info.Phnum, base, info.Entry)
	}()
	if err != nil {
		return efault
	}
	// execve resets caught handlers to SIG_DFL; ignored
	// dispositions and the blocked mask survive, pending
	// signals are flushed.
	for sig, a := range m.sigActions {
		if a.handler != sigIgn {
			m.sigActions[sig] = sigAction{}
		}
	}
	m.sigPending = 0
	m.sigPendingFrom = [65]pendingInfo{}
	m.exitSig = 0
	// The old image's mappings are gone with it: write back the
	// shared ones and release their descriptions before the memory
	// is replaced (the descriptor table itself survives).
	m.dropMappings()
	m.Mem = mem
	m.CPU = cpu.New(entry)
	m.CPU.SetReg(2, sp)
	m.SetBrk(info.Brk)
	m.mmapNext = 0
	m.mmapFree = nil
	m.ExitCode = nil
	return 0
}
