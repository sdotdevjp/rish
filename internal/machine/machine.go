// Package machine ties the CPU, memory and the Linux syscall layer
// together. Syscall numbers follow the RISC-V Linux ABI (asm-generic
// unistd): read=63, write=64, exit=93, exit_group=94, brk=214. Unknown
// syscalls return -ENOSYS instead of stopping the guest.
package machine

import (
	"errors"
	"fmt"
	"os"

	"github.com/sdotdevjp/rish/internal/cpu"
	"github.com/sdotdevjp/rish/internal/memory"
)

const (
	SysDup              = 23
	SysDup3             = 24
	SysFcntl            = 25
	SysIoctl            = 29
	SysMknodat          = 33
	SysMkdirat          = 34
	SysUnlinkat         = 35
	SysSymlinkat        = 36
	SysLinkat           = 37
	SysRenameat         = 38
	SysStatfs           = 43
	SysFstatfs          = 44
	SysTruncate         = 45
	SysFtruncate        = 46
	SysFaccessat        = 48
	SysFchmod           = 52
	SysFchmodat         = 53
	SysFchownat         = 54
	SysFchown           = 55
	SysReadlinkat       = 78
	SysUtimensat        = 88
	SysGetcwd           = 17
	SysChdir            = 49
	SysFchdir           = 50
	SysOpenat           = 56
	SysClose            = 57
	SysPipe2            = 59
	SysGetdents64       = 61
	SysLseek            = 62
	SysRead             = 63
	SysWrite            = 64
	SysReadv            = 65
	SysWritev           = 66
	SysPread64          = 67
	SysPwrite64         = 68
	SysPpoll            = 73
	SysSchedSetaffinity = 122
	SysSchedGetaffinity = 123
	SysNanosleep        = 101
	SysClockGettime     = 113
	SysClockGetres      = 114
	SysClockNanosleep   = 115
	SysGettimeofday     = 169
	SysNewfstatat       = 79
	SysFstat            = 80
	SysExit             = 93
	SysExitGroup        = 94
	SysSetTidAddress    = 96
	SysSetRobustList    = 99
	SysUname            = 160
	SysSetpgid          = 154
	SysGetpgid          = 155
	SysGetsid           = 156
	SysSetsid           = 157
	SysGetgroups        = 158
	SysUmask            = 166
	SysGetpid           = 172
	SysGetppid          = 173
	SysGetuid           = 174
	SysGeteuid          = 175
	SysGetgid           = 176
	SysGetegid          = 177
	SysGettid           = 178
	SysBrk              = 214
	SysMunmap           = 215
	SysClone            = 220
	SysExecve           = 221
	SysMmap             = 222
	SysMprotect         = 226
	SysMsync            = 227
	SysWait4            = 260
	SysPrlimit64        = 261
	SysRenameat2        = 276
	SysFchmodat2        = 452
)

// Negative errno values in two's-complement form, as a guest sees them
// in a0 after a failed syscall.
const (
	eintr  = ^uint64(3)  // -4
	ebadf  = ^uint64(8)  // -9
	enomem = ^uint64(11) // -12
	efault = ^uint64(13) // -14
	enodev = ^uint64(18) // -19
	einval = ^uint64(21) // -22
	enotty = ^uint64(24) // -25
	enosys = ^uint64(37) // -38
)

var ErrStepLimit = errors.New("step limit exceeded")

type Machine struct {
	CPU      *cpu.CPU
	Mem      *memory.Memory
	Output   []byte // everything the guest wrote to fd 1 and 2, in order
	Stdin    []byte // bytes the guest reads from fd 0; empty means EOF
	ExitCode *int
	Trace    bool // log every syscall to stderr (set from RISH_TRACE)
	// SelfPath is the host path of the program the machine was
	// started with. execve falls back to it when the guest path does
	// not resolve to a RISC-V executable on the host — how a shell
	// re-executes its own binary for applets whose links live in a
	// guest rootfs rish does not have yet.
	SelfPath string
	// Root is the host directory that acts as the guest's "/"
	// (an Alpine rootfs, say). Empty means no root: guest paths
	// pass through to the host filesystem.
	Root string
	// Terminal, when set, makes fds 0, 1 and 2 a virtual
	// terminal for the tty ioctls (see tty.go). It is off by
	// default: the stdin buffer and captured output are not a
	// terminal, and guests must not be told they are.
	Terminal bool
	ttyState *ttyState
	cwd      string // guest working directory (root mode only); "" means "/"
	brk      uint64
	brkBase  uint64 // the initial break; the guest cannot shrink below it
	mmapNext uint64 // bump cursor for anonymous mmap, 0 = not started
	mmapFree []mapRange
	mappings []*fileMapping
	fds      map[uint64]*fileDesc

	// Process state for clone/wait4. There is only ever one running
	// process: a forked child runs to completion inside the clone
	// syscall (see proc.go), leaving a zombie its parent reaps.
	// Signal state (see signal.go): dispositions, the blocked
	// mask and blocked-but-pending signals. exitSig records the
	// signal that killed the process, for wait4's status.
	sigActions     [65]sigAction
	sigMask        uint64
	sigPending     uint64
	sigPendingFrom [65]pendingInfo
	sigDelivered   bool // a signal handler was entered; a0 is already set
	exitSig        int

	pid          uint64
	ppid         uint64 // parent pid (0 for the initial process)
	pgid         uint64 // process group id; 0 means not yet initialised
	sid          uint64 // session id
	umask        uint64 // file creation mask (see ids.go)
	affinity     uint64 // CPU affinity mask (see affinity.go); 0 = unset
	nextPid      uint64
	liveChildren int // forked children not yet reaped by wait4
	zombies      map[uint64]uint64
	runErr       error // fatal error from a nested (child) run
	stepLimit    uint64
}

func New(memSize int, entry uint64) *Machine {
	return &Machine{CPU: cpu.New(entry), Mem: memory.New(memSize)}
}

// Run executes until the guest exits (or faults). maxSteps is a safety
// net against runaway guests, not a scheduling policy.
func (m *Machine) Run(maxSteps uint64) error {
	m.stepLimit = maxSteps
	return m.runLoop()
}

// runLoop is Run's loop, also used to run a forked child to completion
// inside the clone syscall.
func (m *Machine) runLoop() error {
	var steps uint64
	for m.ExitCode == nil {
		if steps >= m.stepLimit {
			return ErrStepLimit
		}
		steps++
		kind, err := m.CPU.Step(m.Mem)
		if err != nil {
			return err
		}
		switch kind {
		case cpu.Continue:
		case cpu.Ecall:
			m.handleSyscall()
			if m.runErr != nil {
				return m.runErr
			}
		case cpu.Ebreak:
			code := 1
			m.ExitCode = &code
		}
	}
	return nil
}

// pidVal returns the current process id, initialising the process
// state on first use: the initial process is pid 1.
func (m *Machine) pidVal() uint64 {
	if m.pid == 0 {
		m.pid = 1
		m.nextPid = 2
	}
	return m.pid
}

// SetBrk initialises the program break to the end of the loaded image.
func (m *Machine) SetBrk(v uint64) {
	m.brk = v
	m.brkBase = v
}

// auxv keys (Linux ELF auxiliary vector).
const (
	atNull   = 0
	atPhdr   = 3
	atPhent  = 4
	atPhnum  = 5
	atPagesz = 6
	atBase   = 7
	atEntry  = 9
	atUID    = 11
	atEUID   = 12
	atGID    = 13
	atEGID   = 14
	atHwcap  = 16
	atSecure = 23
	atRandom = 25
	atExecFn = 31
)

// SetupStack builds the Linux initial stack at the top of guest memory:
// argc, argv pointers, a null envp, and the auxiliary vector, with the
// argument strings and the AT_RANDOM bytes above them. It returns the
// initial stack pointer (16-byte aligned).
//
// phdr, phnum and entry describe the main executable. base is the load
// bias of the interpreter (AT_BASE); it is only emitted when an
// interpreter was loaded (base != 0), matching the kernel, which omits
// AT_BASE for static images.
func (m *Machine) SetupStack(argv []string, phdr, phnum, base, entry uint64) (uint64, error) {
	return m.SetupStackEnv(argv, nil, phdr, phnum, base, entry)
}

// SetupStackEnv is SetupStack with an environment: the envp strings
// follow argv on the stack, as execve arranges them.
func (m *Machine) SetupStackEnv(argv, envp []string, phdr, phnum, base, entry uint64) (uint64, error) {
	sp := m.Mem.Size()
	// Argument and environment strings, written top-down.
	ptrs := make([]uint64, len(argv))
	for i := len(argv) - 1; i >= 0; i-- {
		sp -= uint64(len(argv[i]) + 1)
		if err := m.Mem.WriteBytes(sp, append([]byte(argv[i]), 0)); err != nil {
			return 0, err
		}
		ptrs[i] = sp
	}
	envPtrs := make([]uint64, len(envp))
	for i := len(envp) - 1; i >= 0; i-- {
		sp -= uint64(len(envp[i]) + 1)
		if err := m.Mem.WriteBytes(sp, append([]byte(envp[i]), 0)); err != nil {
			return 0, err
		}
		envPtrs[i] = sp
	}
	// 16 bytes for AT_RANDOM (deterministic; the guest only needs
	// entropy-shaped bytes for its stack canary and allocator secret).
	sp -= 16
	randomAddr := sp
	random := []byte{0x72, 0x69, 0x73, 0x68, 0x2d, 0x72, 0x61, 0x6e,
		0x64, 0x6f, 0x6d, 0x2d, 0x76, 0x31, 0x00, 0x9d}
	if err := m.Mem.WriteBytes(sp, random); err != nil {
		return 0, err
	}

	aux := [][2]uint64{
		{atPhdr, phdr},
		{atPhent, 56},
		{atPhnum, phnum},
		{atPagesz, 4096},
		{atEntry, entry},
	}
	if base != 0 {
		aux = append(aux, [2]uint64{atBase, base})
	}
	if len(ptrs) > 0 {
		// AT_EXECFN points at the argv[0] string, as the kernel sets
		// it to the filename passed to execve.
		aux = append(aux, [2]uint64{atExecFn, ptrs[0]})
	}
	aux = append(aux, [][2]uint64{
		{atUID, 1000},
		{atEUID, 1000},
		{atGID, 1000},
		{atEGID, 1000},
		{atHwcap, 1<<0 | 1<<8 | 1<<12 | 1<<2 | 1<<3 | 1<<5}, // A, I, M, C, D, F
		{atSecure, 0},
		{atRandom, randomAddr},
		{atNull, 0},
	}...)
	words := 1 + len(argv) + 1 + len(envp) + 1 + 2*len(aux) // argc, argv+NULL, envp+NULL, auxv
	total := (uint64(words*8) + 15) &^ 15                   // pad above the vector
	sp = (sp &^ 0xf) - total
	w := func(i int, v uint64) error {
		return m.Mem.WriteUint64(sp+uint64(i*8), v)
	}
	i := 0
	put := func(v uint64) error {
		if err := w(i, v); err != nil {
			return err
		}
		i++
		return nil
	}
	if err := put(uint64(len(argv))); err != nil {
		return 0, err
	}
	for _, p := range ptrs {
		if err := put(p); err != nil {
			return 0, err
		}
	}
	if err := put(0); err != nil { // argv NULL terminator
		return 0, err
	}
	for _, p := range envPtrs {
		if err := put(p); err != nil {
			return 0, err
		}
	}
	if err := put(0); err != nil { // envp NULL terminator
		return 0, err
	}
	for _, kv := range aux {
		if err := put(kv[0]); err != nil {
			return 0, err
		}
		if err := put(kv[1]); err != nil {
			return 0, err
		}
	}
	return sp, nil
}

// uname fills a struct utsname (six 65-byte fields) at addr.
func (m *Machine) uname(addr uint64) uint64 {
	fields := []string{"Linux", "rish", "6.6.0", "#1", "riscv64", ""}
	buf := make([]byte, 6*65)
	for i, f := range fields {
		copy(buf[i*65:], f)
	}
	if err := m.Mem.WriteBytes(addr, buf); err != nil {
		return efault
	}
	return 0
}

func (m *Machine) handleSyscall() {
	n := m.CPU.Reg(17) // a7
	if m.Trace {
		fmt.Fprintf(os.Stderr, "syscall %d a0=%x a1=%x a2=%x a3=%x pc=%x\n",
			n, m.CPU.Reg(10), m.CPU.Reg(11), m.CPU.Reg(12), m.CPU.Reg(13), m.CPU.PC)
	}
	a0 := m.CPU.Reg(10)
	a1 := m.CPU.Reg(11)
	a2 := m.CPU.Reg(12)
	a3 := m.CPU.Reg(13)
	a4 := m.CPU.Reg(14)
	a5 := m.CPU.Reg(15)
	m.sigDelivered = false
	var ret uint64
	switch n {
	case SysKill:
		ret = m.kill(int64(a0), int(a1))
	case SysTkill:
		ret = m.tgkill(int64(m.pidVal()), int64(a0), int(a1))
	case SysTgkill:
		ret = m.tgkill(int64(a0), int64(a1), int(a2))
	case SysRtSigaction:
		ret = m.rtSigaction(int(a0), a1, a2, a3)
	case SysRtSigprocmask:
		ret = m.rtSigprocmask(a0, a1, a2, a3)
	case SysRtSigpending:
		ret = m.rtSigpending(a0)
	case SysRtSigreturn:
		ret = m.rtSigreturn()
	case SysGetcwd:
		ret = m.getcwd(a0, a1)
	case SysChdir:
		ret = m.chdir(a0)
	case SysFchdir:
		ret = m.fchdir(a0)
	case SysPipe2:
		ret = m.pipe2(a0, a1)
	case SysClone:
		ret = m.clone(a0, a1, a2, a3, a4)
	case SysExecve:
		ret = m.execve(a0, a1, a2)
	case SysWait4:
		ret = m.wait4(a0, a1, a2)
	case SysGetpid, SysGettid:
		ret = m.pidVal()
	case SysGetppid:
		ret = m.getppid()
	case SysGetpgid:
		ret = m.getpgid(a0)
	case SysGetsid:
		ret = m.getsid(a0)
	case SysSetsid:
		ret = m.setsid()
	case SysSetpgid:
		ret = m.setpgid(a0, a1)
	case SysGetgroups:
		ret = m.getgroups(a0)
	case SysUmask:
		ret = m.umaskSys(a0)
	case SysGetuid, SysGeteuid, SysGetgid, SysGetegid:
		ret = 1000 // the uid/gid the auxv already advertises
	case SysFcntl:
		ret = m.fcntl(a0, a1, a2)
	case SysDup:
		ret = m.dupFd(a0)
	case SysDup3:
		ret = m.dup3(a0, a1, a2)
	case SysUnlinkat:
		ret = m.unlinkat(a0, a1, a2)
	case SysMknodat:
		ret = m.mknodat(a0, a1, a2, a3)
	case SysMkdirat:
		ret = m.mkdirat(a0, a1, a2)
	case SysSymlinkat:
		ret = m.symlinkat(a0, a1, a2)
	case SysLinkat:
		ret = m.linkat(a0, a1, a2, a3, a4)
	case SysRenameat:
		ret = m.renameat(a0, a1, a2, a3)
	case SysRenameat2:
		ret = m.renameat2(a0, a1, a2, a3, a4)
	case SysReadlinkat:
		ret = m.readlinkat(a0, a1, a2, a3)
	case SysFaccessat:
		ret = m.faccessat(a0, a1, a2, a3)
	case SysFchmod:
		ret = m.fchmod(a0, a1)
	case SysFchmodat:
		ret = m.fchmodat(a0, a1, a2)
	case SysFchmodat2:
		ret = m.fchmodat2(a0, a1, a2, a3)
	case SysFchown:
		ret = m.fchown(a0, a1, a2)
	case SysFchownat:
		ret = m.fchownat(a0, a1, a2, a3, a4)
	case SysTruncate:
		ret = m.truncatePath(a0, a1)
	case SysFtruncate:
		ret = m.ftruncate(a0, a1)
	case SysUtimensat:
		ret = m.utimensat(a0, a1, a2, a3)
	case SysOpenat:
		ret = m.openat(a0, a1, a2, a3)
	case SysClose:
		ret = m.closeFd(a0)
	case SysGetdents64:
		ret = m.getdents64(a0, a1, a2)
	case SysLseek:
		ret = m.lseek(a0, a1, a2)
	case SysWrite:
		ret = m.writeFd(a0, a1, a2)
	case SysRead:
		ret = m.readFd(a0, a1, a2)
	case SysWritev:
		ret = m.writevFd(a0, a1, a2)
	case SysReadv:
		ret = m.readvFd(a0, a1, a2)
	case SysPread64:
		ret = m.pread(a0, a1, a2, a3, a4)
	case SysPwrite64:
		ret = m.pwrite(a0, a1, a2, a3, a4)
	case SysPpoll:
		ret = m.ppoll(a0, a1, a2)
	case SysSchedSetaffinity:
		ret = m.schedSetaffinity(a0, a1, a2)
	case SysSchedGetaffinity:
		ret = m.schedGetaffinity(a0, a1, a2)
	case SysNanosleep:
		ret = m.nanosleep(a0, a1)
	case SysClockGettime:
		ret = m.clockGettime(a0, a1)
	case SysClockGetres:
		ret = m.clockGetres(a0, a1)
	case SysClockNanosleep:
		ret = m.clockNanosleep(a0, a1, a2, a3)
	case SysGettimeofday:
		ret = m.gettimeofday(a0, a1)
	case SysGetrandom:
		ret = m.getrandom(a0, a1, a2)
	case SysSocket:
		ret = m.socket(a0, a1, a2)
	case SysSocketpair:
		ret = m.socketpair(a0, a1, a2, a3)
	case SysBind:
		ret = m.bind(a0, a1, a2)
	case SysListen:
		ret = m.listen(a0, a1)
	case SysAccept:
		ret = m.accept4(a0, a1, a2, 0)
	case SysAccept4:
		ret = m.accept4(a0, a1, a2, a3)
	case SysConnect:
		ret = m.connect(a0, a1, a2)
	case SysGetsockname:
		ret = m.sockname(a0, a1, a2, false)
	case SysGetpeername:
		ret = m.sockname(a0, a1, a2, true)
	case SysSendto:
		ret = m.sendto(a0, a1, a2, a3, a4, m.CPU.Reg(15))
	case SysRecvfrom:
		ret = m.recvfrom(a0, a1, a2, a3, a4, m.CPU.Reg(15))
	case SysSetsockopt:
		ret = m.setsockopt(a0, a1, a2, a3, a4)
	case SysGetsockopt:
		ret = m.getsockopt(a0, a1, a2, a3, a4)
	case SysShutdown:
		ret = m.shutdown(a0, a1)
	case SysSendmsg:
		ret = m.sendmsg(a0, a1, a2)
	case SysRecvmsg:
		ret = m.recvmsg(a0, a1, a2)
	case SysStatfs:
		ret = m.statfs(a0, a1)
	case SysFstatfs:
		ret = m.fstatfs(a0, a1)
	case SysNewfstatat:
		ret = m.newfstatat(a0, a1, a2, a3)
	case SysFstat:
		ret = m.fstat(a0, a1)
	case SysIoctl:
		ret = m.ioctl(a0, a1, a2)
	case SysSetTidAddress:
		ret = m.pidVal() // single-threaded: the tid is the pid
	case SysSetRobustList:
		ret = 0 // accepted; there are no other threads to be robust for
	case SysPrlimit64:
		ret = 0 // no limits are enforced yet
	case SysUname:
		ret = m.uname(a0)
	case SysMmap:
		ret = m.mmap(a0, a1, a2, a3, a4, a5)
	case SysMunmap:
		ret = m.munmap(a0, a1)
	case SysMsync:
		ret = m.msync(a0, a1, a2)
	case SysMprotect:
		ret = 0 // memory is never protected yet
	case SysExit, SysExitGroup:
		code := int(a0)
		m.ExitCode = &code
		ret = 0
	case SysBrk:
		// Like the kernel: an unsatisfiable request leaves the break
		// unchanged and returns it, rather than failing.
		if a0 >= m.brkBase && a0 <= m.Mem.Size() {
			m.brk = a0
		}
		ret = m.brk
	default:
		ret = enosys
	}
	if !m.sigDelivered {
		m.CPU.SetReg(10, ret)
	}
}
