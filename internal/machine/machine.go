// Package machine ties the CPU, memory and the Linux syscall layer
// together. Syscall numbers follow the RISC-V Linux ABI (asm-generic
// unistd): read=63, write=64, exit=93, exit_group=94, brk=214. Unknown
// syscalls return -ENOSYS instead of stopping the guest.
package machine

import (
	"errors"

	"github.com/sdotdevjp/rish/internal/cpu"
	"github.com/sdotdevjp/rish/internal/memory"
)

const (
	SysIoctl         = 29
	SysRead          = 63
	SysWrite         = 64
	SysReadv         = 65
	SysWritev        = 66
	SysExit          = 93
	SysExitGroup     = 94
	SysSetTidAddress = 96
	SysSetRobustList = 99
	SysUname         = 160
	SysBrk           = 214
	SysMunmap        = 215
	SysMmap          = 222
	SysMprotect      = 226
	SysPrlimit64     = 261
)

// Negative errno values in two's-complement form, as a guest sees them
// in a0 after a failed syscall.
const (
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
	ExitCode *int
	brk      uint64
	brkBase  uint64 // the initial break; the guest cannot shrink below it
	mmapNext uint64 // bump cursor for anonymous mmap, 0 = not started
}

func New(memSize int, entry uint64) *Machine {
	return &Machine{CPU: cpu.New(entry), Mem: memory.New(memSize)}
}

// Run executes until the guest exits (or faults). maxSteps is a safety
// net against runaway guests, not a scheduling policy.
func (m *Machine) Run(maxSteps uint64) error {
	var steps uint64
	for m.ExitCode == nil {
		if steps >= maxSteps {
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
		case cpu.Ebreak:
			code := 1
			m.ExitCode = &code
		}
	}
	return nil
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
	sp := m.Mem.Size()
	// Argument strings, written top-down.
	ptrs := make([]uint64, len(argv))
	for i := len(argv) - 1; i >= 0; i-- {
		sp -= uint64(len(argv[i]) + 1)
		if err := m.Mem.WriteBytes(sp, append([]byte(argv[i]), 0)); err != nil {
			return 0, err
		}
		ptrs[i] = sp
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
		{atHwcap, 1<<0 | 1<<8 | 1<<12 | 1<<2}, // A, I, M, C
		{atSecure, 0},
		{atRandom, randomAddr},
		{atNull, 0},
	}...)
	words := 1 + len(argv) + 1 + 1 + 2*len(aux) // argc, argv+NULL, envp NULL, auxv
	total := (uint64(words*8) + 15) &^ 15       // pad above the vector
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
	if err := put(0); err != nil { // envp: empty, just the NULL terminator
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

// writev implements writev: iovcnt iovec entries of {base, len} at iov.
func (m *Machine) writev(fd, iov, iovcnt uint64) uint64 {
	if fd != 1 && fd != 2 {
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
		buf := make([]byte, length)
		if err := m.Mem.ReadBytes(base, buf); err != nil {
			return efault
		}
		m.Output = append(m.Output, buf...)
		total += length
	}
	return total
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

const mapAnonymous = 0x20

// mmap serves anonymous mappings from a bump arena in the upper half
// of guest memory. File-backed mappings return ENODEV.
func (m *Machine) mmap(addr, length, flags uint64) uint64 {
	if flags&mapAnonymous == 0 {
		return enodev
	}
	if length == 0 {
		return einval
	}
	if m.mmapNext == 0 {
		m.mmapNext = (m.Mem.Size() / 2) &^ 0xfff
	}
	start := m.mmapNext
	end := start + (length+0xfff)&^0xfff
	if end > m.Mem.Size() {
		return enomem
	}
	m.mmapNext = end
	return start
}

func (m *Machine) handleSyscall() {
	n := m.CPU.Reg(17) // a7
	a0 := m.CPU.Reg(10)
	a1 := m.CPU.Reg(11)
	a2 := m.CPU.Reg(12)
	a3 := m.CPU.Reg(13)
	var ret uint64
	switch n {
	case SysWrite:
		if a0 != 1 && a0 != 2 {
			ret = ebadf
			break
		}
		buf := make([]byte, a2)
		if err := m.Mem.ReadBytes(a1, buf); err != nil {
			ret = efault
		} else {
			m.Output = append(m.Output, buf...)
			ret = a2
		}
	case SysRead:
		// No stdin yet: fd 0 reads see EOF, everything else is EBADF.
		if a0 == 0 {
			ret = 0
		} else {
			ret = ebadf
		}
	case SysWritev:
		ret = m.writev(a0, a1, a2)
	case SysReadv:
		if a0 == 0 {
			ret = 0 // stdin is at EOF
		} else {
			ret = ebadf
		}
	case SysIoctl:
		// No terminal exists yet; musl probes stdout with TIOCGWINSZ
		// and treats ENOTTY as "not a tty", which is all it needs.
		if a0 <= 2 {
			ret = enotty
		} else {
			ret = ebadf
		}
	case SysSetTidAddress:
		ret = 1 // single-threaded: the tid is always 1
	case SysSetRobustList:
		ret = 0 // accepted; there are no other threads to be robust for
	case SysPrlimit64:
		ret = 0 // no limits are enforced yet
	case SysUname:
		ret = m.uname(a0)
	case SysMmap:
		ret = m.mmap(a0, a1, a3)
	case SysMunmap, SysMprotect:
		ret = 0 // memory is never unmapped or protected yet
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
	m.CPU.SetReg(10, ret)
}
