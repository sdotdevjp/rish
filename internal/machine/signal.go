package machine

import (
	"encoding/binary"

	"github.com/sdotdevjp/rish/internal/cpu"
)

// Signals: kill/tkill/tgkill (129/130/131), rt_sigaction (134),
// rt_sigprocmask (135), rt_sigpending (136) and rt_sigreturn (139),
// following the RISC-V (asm-generic) ABI and the kernel's rt_sigframe
// layout.
//
// There is only ever one running process and signals are only ever
// sent by the process to itself (raise, kill(getpid(), …), abort), so
// delivery is synchronous: a signal that is not blocked is acted on
// inside the sending syscall. A caught signal runs its handler before
// the interrupted code resumes: the interrupted register state is
// saved in an rt_sigframe on the guest stack, the handler is entered
// with a0=sig, a1=&siginfo, a2=&ucontext, sp at the frame base and ra
// pointing at a two-instruction trampoline at the end of the frame
// (addi a7, zero, 139; ecall — the same code the kernel's VDSO and
// no-MMU trampolines use, since rish has no VDSO), and rt_sigreturn
// restores the saved state from the frame at sp. A blocked signal is
// recorded as pending and delivered when it is unblocked, either by
// rt_sigprocmask or by a sigreturn that restores a mask without it.
//
// Default dispositions follow the kernel: SIGCHLD, SIGURG, SIGWINCH
// and SIGCONT are ignored; the stop signals (SIGSTOP, SIGTSTP,
// SIGTTIN, SIGTTOU) are also treated as ignored, because a stopped
// process could never be continued in a model with no scheduler —
// except SIGKILL and SIGSTOP's sibling rule: SIGKILL always
// terminates. Termination by a signal is recorded in exitSig so a
// parent's wait4 reports the killing signal, and the CLI exit status
// is 128+sig, as a shell would report. SIGKILL and SIGSTOP can be
// neither caught, ignored nor blocked. Real-time signals (32–64)
// share the standard machinery, with SIG_DFL terminating.

const (
	SysKill          = 129
	SysTkill         = 130
	SysTgkill        = 131
	SysRtSigaction   = 134
	SysRtSigprocmask = 135
	SysRtSigpending  = 136
	SysRtSigreturn   = 139
)

const (
	esrch = ^uint64(2) // -3
)

const (
	sigKill = 9
	sigStop = 19
)

// Signal numbers whose default action is to be ignored (SIGCONT
// resumes a stopped process; with no stopped state it is a no-op).
func sigDefaultIgnore(sig int) bool {
	switch sig {
	case 17, 18, 23, 28: // SIGCHLD, SIGCONT, SIGURG, SIGWINCH
		return true
	}
	return false
}

// Stop signals: ignored here, see the package comment above.
func sigDefaultStop(sig int) bool {
	switch sig {
	case 19, 20, 21, 22: // SIGSTOP, SIGTSTP, SIGTTIN, SIGTTOU
		return true
	}
	return false
}

const (
	sigDfl = 0
	sigIgn = 1
)

// sigAction is one signal disposition: a handler address (0 =
// SIG_DFL, 1 = SIG_IGN), the kernel sigaction flags and the extra
// mask to apply while the handler runs.
type sigAction struct {
	handler uint64
	flags   uint64
	mask    uint64
}

const (
	saNoDefer   = 0x40000000
	saResetHand = 0x80000000
)

// rt_sigframe layout (kernel arch/riscv): siginfo_t (128 bytes) at
// 0, then struct ucontext at 128. Inside the ucontext, uc_sigmask is
// at 40 (the kernel writes 8 bytes; the rest of the 128-byte
// userspace sigset_t is reserved) and uc_mcontext at 176 (the offset
// is 16-aligned for the FP state). Inside the mcontext, gregs[32] is
// at 0 — gregs[0] is the pc, gregs[i] is xi — and the FP register
// union is at 256, holding 32 raw 64-bit values and the fcsr. The
// fixed frame is 1088 bytes; the sigreturn trampoline follows it,
// as in the kernel's no-MMU frame.
const (
	sigFrameSize   = 1088
	sigTrampOffset = 1088
	sigFrameTotal  = 1104 // frame + trampoline, 16-byte aligned

	sigInfoSize = 128
	sigUC       = 128 // offset of struct ucontext in the frame
	sigUCMask   = 40  // offset of uc_sigmask in the ucontext
	sigUCMctx   = 176 // offset of uc_mcontext in the ucontext
	sigMctxFP   = 256 // offset of the FP union in the mcontext
	siCodeUser  = 0   // SI_USER: sent by kill
	siCodeTkill = -6  // SI_TKILL: sent by tkill/tgkill/raise
)

func sigBit(sig int) uint64 { return uint64(1) << (sig - 1) }

// unblockable is the mask of signals that can never be blocked.
func sigUnblockable() uint64 { return sigBit(sigKill) | sigBit(sigStop) }

// sigStateValid reports whether sig is a deliverable signal number.
func sigValid(sig int) bool { return sig >= 1 && sig <= 64 }

// rtSigaction serves rt_sigaction(sig, act, oldact, size). The
// kernel struct on RISC-V is 24 bytes: handler, flags, then the
// 8-byte mask (musl's wrapper appends an unused pointer it never
// reads back). The sigsetsize argument must be 8.
func (m *Machine) rtSigaction(sig int, actAddr, oldAddr, size uint64) uint64 {
	if !sigValid(sig) || size != 8 {
		return einval
	}
	if oldAddr != 0 {
		old := m.sigActions[sig]
		if err := m.writeSigaction(oldAddr, old); err != nil {
			return efault
		}
	}
	if actAddr != 0 {
		a, err := m.readSigaction(actAddr)
		if err != nil {
			return efault
		}
		m.sigActions[sig] = a
	}
	return 0
}

func (m *Machine) readSigaction(addr uint64) (sigAction, error) {
	var a sigAction
	var err error
	if a.handler, err = m.Mem.ReadUint64(addr); err != nil {
		return a, err
	}
	if a.flags, err = m.Mem.ReadUint64(addr + 8); err != nil {
		return a, err
	}
	if a.mask, err = m.Mem.ReadUint64(addr + 16); err != nil {
		return a, err
	}
	return a, nil
}

func (m *Machine) writeSigaction(addr uint64, a sigAction) error {
	if err := m.Mem.WriteUint64(addr, a.handler); err != nil {
		return err
	}
	if err := m.Mem.WriteUint64(addr+8, a.flags); err != nil {
		return err
	}
	return m.Mem.WriteUint64(addr+16, a.mask)
}

// rtSigprocmask serves rt_sigprocmask(how, set, oldset, size):
// how 0/1/2 is SIG_BLOCK / SIG_UNBLOCK / SIG_SETMASK. Unblocking a
// signal with a pending instance delivers it before the syscall
// returns to guest code.
func (m *Machine) rtSigprocmask(how, setAddr, oldAddr, size uint64) uint64 {
	if size != 8 {
		return einval
	}
	if oldAddr != 0 {
		if err := m.Mem.WriteUint64(oldAddr, m.sigMask); err != nil {
			return efault
		}
	}
	if setAddr == 0 {
		return 0
	}
	set, err := m.Mem.ReadUint64(setAddr)
	if err != nil {
		return efault
	}
	switch how {
	case 0: // SIG_BLOCK
		m.sigMask |= set
	case 1: // SIG_UNBLOCK
		m.sigMask &^= set
	case 2: // SIG_SETMASK
		m.sigMask = set
	default:
		return einval
	}
	m.sigMask &^= sigUnblockable()
	m.deliverPending(0)
	return 0
}

// rtSigpending serves rt_sigpending(set): the set of blocked,
// pending signals.
func (m *Machine) rtSigpending(setAddr uint64) uint64 {
	if err := m.Mem.WriteUint64(setAddr, m.sigPending&m.sigMask); err != nil {
		return efault
	}
	return 0
}

// kill serves kill(pid, sig). Only the process itself (by pid, by
// process group 0, or by its own negative pgid) and zombies it has
// not reaped (signalling a zombie succeeds and does nothing, as on
// Linux) are valid targets; anything else is ESRCH. sig 0 is the
// existence check and delivers nothing.
func (m *Machine) kill(pid int64, sig int) uint64 {
	if sig < 0 || sig > 64 {
		return einval
	}
	self := int64(m.pidVal())
	switch {
	case pid == self || pid == 0 || pid == -self:
		// self
	case pid > 0:
		if _, ok := m.zombies[uint64(pid)]; ok {
			return 0
		}
		return esrch
	default:
		return esrch
	}
	if sig == 0 {
		return 0
	}
	return m.sendSignal(sig, siCodeUser, m.pidVal(), 0)
}

// tkill serves tkill(tid, sig) and tgkill serves tgkill(tgid, tid,
// sig): the only thread is the process itself.
func (m *Machine) tgkill(tgid, tid int64, sig int) uint64 {
	if sig < 0 || sig > 64 {
		return einval
	}
	if tgid != int64(m.pidVal()) || tid != int64(m.pidVal()) {
		return esrch
	}
	if sig == 0 {
		return 0
	}
	return m.sendSignal(sig, siCodeTkill, m.pidVal(), 0)
}

// sendSignal acts on one signal sent to the running process and
// returns the sending syscall's return value. syscallRet is the
// value the interrupted context must see in a0 when it resumes
// (0 for the sending syscalls themselves).
func (m *Machine) sendSignal(sig int, code int32, sender uint64, syscallRet uint64) uint64 {
	bit := sigBit(sig)
	if sig != sigKill && m.sigMask&bit != 0 {
		m.sigPending |= bit
		m.sigPendingFrom[sig] = pendingInfo{code: code, pid: sender}
		return 0
	}
	return m.actOnSignal(sig, code, sender, syscallRet)
}

// actOnSignal carries out a signal that is not blocked: ignore it,
// terminate the process with it, or deliver it to its handler.
func (m *Machine) actOnSignal(sig int, code int32, sender uint64, syscallRet uint64) uint64 {
	if sig == sigKill {
		m.terminateBySignal(sig)
		return 0
	}
	a := m.sigActions[sig]
	switch {
	case a.handler == sigIgn:
		return 0
	case a.handler == sigDfl:
		if sigDefaultIgnore(sig) || sigDefaultStop(sig) {
			return 0
		}
		m.terminateBySignal(sig)
		return 0
	default:
		m.deliverSignal(sig, a, code, sender, syscallRet)
		return 0
	}
}

// terminateBySignal ends the process as if the signal killed it:
// the wait4 status carries the signal and the process exit status
// is 128+sig.
func (m *Machine) terminateBySignal(sig int) {
	m.exitSig = sig
	code := 128 + sig
	m.ExitCode = &code
}

// deliverPending delivers the lowest-numbered pending signal that
// is no longer blocked, if any. savedA0 is the a0 the interrupted
// context resumes with.
func (m *Machine) deliverPending(savedA0 uint64) {
	for sig := 1; sig <= 64; sig++ {
		bit := sigBit(sig)
		if m.sigPending&bit == 0 || m.sigMask&bit != 0 {
			continue
		}
		m.sigPending &^= bit
		info := m.sigPendingFrom[sig]
		m.actOnSignal(sig, info.code, info.pid, savedA0)
		return // one at a time; sigreturn looks for the next
	}
}

// deliverSignal builds the rt_sigframe and enters the handler.
// The interrupted context — every register, the FP registers and
// the signal mask — is saved in the frame; rtSigreturn restores it.
func (m *Machine) deliverSignal(sig int, a sigAction, code int32, sender uint64, syscallRet uint64) {
	sp := m.CPU.Reg(2)
	frame := (sp - sigFrameTotal) &^ 0xf
	buf := make([]byte, sigFrameTotal)
	// siginfo_t: signo, errno, code, then the _kill payload
	// (pid, uid) at offset 16.
	binary.LittleEndian.PutUint32(buf[0:], uint32(sig))
	binary.LittleEndian.PutUint32(buf[8:], uint32(code))
	binary.LittleEndian.PutUint32(buf[16:], uint32(sender))
	binary.LittleEndian.PutUint32(buf[20:], 1000)
	uc := buf[sigUC:]
	// uc_sigmask: the mask in force before delivery.
	binary.LittleEndian.PutUint64(uc[sigUCMask:], m.sigMask)
	mc := uc[sigUCMctx:]
	// gregs: [0]=pc, [i]=xi. a0 holds the interrupted syscall's
	// return value, as it would have if no signal had arrived.
	binary.LittleEndian.PutUint64(mc[0:], m.CPU.PC)
	for i := 1; i < 32; i++ {
		v := m.CPU.Reg(uint(i))
		if i == 10 {
			v = syscallRet
		}
		binary.LittleEndian.PutUint64(mc[i*8:], v)
	}
	// FP state: the raw register bits, then the fcsr.
	for i := 0; i < 32; i++ {
		binary.LittleEndian.PutUint64(mc[sigMctxFP+i*8:], m.CPU.FRegs[i])
	}
	binary.LittleEndian.PutUint32(mc[sigMctxFP+256:], (m.CPU.FRM&0x7)<<5|(m.CPU.FFlags&0x1f))
	// The sigreturn trampoline, at the end of the frame.
	binary.LittleEndian.PutUint32(buf[sigTrampOffset:], cpu.EncodeI(0x13, 17, 0, 0, SysRtSigreturn))
	binary.LittleEndian.PutUint32(buf[sigTrampOffset+4:], cpu.EncodeEcall())
	if err := m.Mem.WriteBytes(frame, buf); err != nil {
		// No room for the frame: the guest cannot be resumed
		// sensibly, so the signal kills it, as a failed kernel
		// frame setup delivers a forced SIGSEGV.
		m.terminateBySignal(11)
		return
	}
	// While the handler runs, its own mask applies, plus the
	// signal itself unless SA_NODEFER.
	newMask := m.sigMask | a.mask
	if a.flags&saNoDefer == 0 {
		newMask |= sigBit(sig)
	}
	m.sigMask = newMask &^ sigUnblockable()
	if a.flags&saResetHand != 0 {
		m.sigActions[sig] = sigAction{}
	}
	m.CPU.PC = a.handler
	m.CPU.SetReg(1, frame+sigTrampOffset) // ra: the trampoline
	m.CPU.SetReg(2, frame)                // sp: the frame base
	m.CPU.SetReg(10, uint64(sig))         // a0: the signal number
	m.CPU.SetReg(11, frame)               // a1: &siginfo (frame+0)
	m.CPU.SetReg(12, frame+sigUC)         // a2: &ucontext
	m.sigDelivered = true
}

// rtSigreturn serves rt_sigreturn: the frame is at sp. It restores
// the saved registers, FP state and signal mask, and resumes at
// the saved pc. A pending signal that the restored mask unblocks
// is delivered on the restored context before it runs.
func (m *Machine) rtSigreturn() uint64 {
	frame := m.CPU.Reg(2)
	uc := frame + sigUC
	mc := uc + sigUCMctx
	mask, err := m.Mem.ReadUint64(uc + sigUCMask)
	if err != nil {
		m.terminateBySignal(11)
		return 0
	}
	pc, err := m.Mem.ReadUint64(mc)
	if err != nil {
		m.terminateBySignal(11)
		return 0
	}
	regs := make([]uint64, 32)
	for i := 1; i < 32; i++ {
		v, err := m.Mem.ReadUint64(mc + uint64(i*8))
		if err != nil {
			m.terminateBySignal(11)
			return 0
		}
		regs[i] = v
	}
	for i := 1; i < 32; i++ {
		m.CPU.SetReg(uint(i), regs[i])
	}
	for i := 0; i < 32; i++ {
		if v, err := m.Mem.ReadUint64(mc + sigMctxFP + uint64(i*8)); err == nil {
			m.CPU.FRegs[i] = v
		}
	}
	if fcsr, err := m.Mem.ReadUint32(mc + sigMctxFP + 256); err == nil {
		m.CPU.FRM = (fcsr >> 5) & 0x7
		m.CPU.FFlags = fcsr & 0x1f
	}
	m.CPU.PC = pc
	m.sigMask = mask &^ sigUnblockable()
	m.sigDelivered = true // a0 is the restored register, not a return value
	m.deliverPending(m.CPU.Reg(10))
	return 0
}

// pendingInfo remembers who sent a blocked signal, for its siginfo.
type pendingInfo struct {
	code int32
	pid  uint64
}
