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
	SysRead      = 63
	SysWrite     = 64
	SysExit      = 93
	SysExitGroup = 94
	SysBrk       = 214
)

// Negative errno values in two's-complement form, as a guest sees them
// in a0 after a failed syscall.
const (
	enosys = ^uint64(37) // -38
	ebadf  = ^uint64(8)  // -9
	efault = ^uint64(13) // -14
)

var ErrStepLimit = errors.New("step limit exceeded")

type Machine struct {
	CPU      *cpu.CPU
	Mem      *memory.Memory
	Output   []byte // everything the guest wrote to fd 1 and 2, in order
	ExitCode *int
	brk      uint64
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

func (m *Machine) handleSyscall() {
	n := m.CPU.Reg(17) // a7
	a0 := m.CPU.Reg(10)
	a1 := m.CPU.Reg(11)
	a2 := m.CPU.Reg(12)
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
	case SysExit, SysExitGroup:
		code := int(a0)
		m.ExitCode = &code
		ret = 0
	case SysBrk:
		if a0 > m.brk {
			m.brk = a0
		}
		ret = m.brk
	default:
		ret = enosys
	}
	m.CPU.SetReg(10, ret)
}
