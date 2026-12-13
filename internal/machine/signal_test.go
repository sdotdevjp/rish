package machine

import (
	"testing"

	"github.com/sdotdevjp/rish/internal/cpu"
)

const (
	sigUsr1 = 10
	sigUsr2 = 12
	sigTerm = 15
	sigChld = 17
	sigPipe = 13
)

func writeAction(t *testing.T, m *Machine, addr uint64, a sigAction) {
	t.Helper()
	if err := m.writeSigaction(addr, a); err != nil {
		t.Fatal(err)
	}
}

func TestRtSigactionInstallAndReadback(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const addr = 0x3000
	writeAction(t, m, addr, sigAction{handler: 0x4000, flags: 0x10000000, mask: sigBit(sigUsr2)})
	if ret := m.rtSigaction(sigUsr1, addr, 0, 8); ret != 0 {
		t.Fatalf("rtSigaction = %#x, want 0", ret)
	}
	if got := m.sigActions[sigUsr1]; got.handler != 0x4000 || got.flags != 0x10000000 || got.mask != sigBit(sigUsr2) {
		t.Errorf("stored action = %+v", got)
	}
	// Read the old disposition back while installing SIG_IGN.
	const addr2 = 0x3100
	writeAction(t, m, addr2, sigAction{handler: sigIgn})
	if ret := m.rtSigaction(sigUsr1, addr2, addr, 8); ret != 0 {
		t.Fatalf("rtSigaction replace = %#x, want 0", ret)
	}
	old, err := m.readSigaction(addr)
	if err != nil {
		t.Fatal(err)
	}
	if old.handler != 0x4000 {
		t.Errorf("old handler = %#x, want 0x4000", old.handler)
	}
	if got := m.sigActions[sigUsr1].handler; got != sigIgn {
		t.Errorf("new handler = %#x, want SIG_IGN", got)
	}
	// Bad signal and bad sigsetsize are EINVAL.
	if ret := m.rtSigaction(0, addr, 0, 8); ret != einval {
		t.Errorf("sig 0 = %#x, want EINVAL", ret)
	}
	if ret := m.rtSigaction(sigUsr1, addr, 0, 4); ret != einval {
		t.Errorf("size 4 = %#x, want EINVAL", ret)
	}
}

func TestSigprocmaskBlockPendingUnblock(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const setAddr = 0x3000
	// Block SIGUSR1, then send it: it must pend, not deliver.
	if err := m.Mem.WriteUint64(setAddr, sigBit(sigUsr1)); err != nil {
		t.Fatal(err)
	}
	if ret := m.rtSigprocmask(0 /* SIG_BLOCK */, setAddr, 0, 8); ret != 0 {
		t.Fatalf("block = %#x", ret)
	}
	if ret := m.kill(int64(m.pidVal()), sigUsr1); ret != 0 {
		t.Fatalf("kill = %#x", ret)
	}
	if m.ExitCode != nil {
		t.Fatal("blocked SIGUSR1 terminated the process")
	}
	if m.sigPending&sigBit(sigUsr1) == 0 {
		t.Fatal("blocked SIGUSR1 is not pending")
	}
	// rt_sigpending reports blocked pending signals.
	const pendAddr = 0x3100
	if ret := m.rtSigpending(pendAddr); ret != 0 {
		t.Fatalf("sigpending = %#x", ret)
	}
	v, err := m.Mem.ReadUint64(pendAddr)
	if err != nil {
		t.Fatal(err)
	}
	if v != sigBit(sigUsr1) {
		t.Errorf("pending set = %#x, want SIGUSR1 bit", v)
	}
	// SIGKILL can never be blocked.
	if err := m.Mem.WriteUint64(setAddr, sigBit(sigKill)); err != nil {
		t.Fatal(err)
	}
	if ret := m.rtSigprocmask(0, setAddr, 0, 8); ret != 0 {
		t.Fatalf("block kill = %#x", ret)
	}
	if m.sigMask&sigBit(sigKill) != 0 {
		t.Error("SIGKILL ended up in the blocked mask")
	}
}

func TestDefaultActionsIgnoreAndTerminate(t *testing.T) {
	m := New(0x10000, CodeAddr)
	// SIGCHLD defaults to ignore.
	if ret := m.kill(int64(m.pidVal()), sigChld); ret != 0 || m.ExitCode != nil {
		t.Errorf("SIGCHLD: ret=%#x exit=%v, want ignored", ret, m.ExitCode)
	}
	// An ignored SIGPIPE does nothing.
	const addr = 0x3000
	writeAction(t, m, addr, sigAction{handler: sigIgn})
	m.rtSigaction(sigPipe, addr, 0, 8)
	if ret := m.kill(int64(m.pidVal()), sigPipe); ret != 0 || m.ExitCode != nil {
		t.Errorf("ignored SIGPIPE: ret=%#x exit=%v", ret, m.ExitCode)
	}
	// SIGTERM defaults to termination by signal.
	if ret := m.kill(int64(m.pidVal()), sigTerm); ret != 0 {
		t.Fatalf("kill SIGTERM = %#x", ret)
	}
	if m.exitSig != sigTerm {
		t.Errorf("exitSig = %d, want %d", m.exitSig, sigTerm)
	}
	if m.ExitCode == nil || *m.ExitCode != 128+sigTerm {
		t.Errorf("exit code = %v, want %d", m.ExitCode, 128+sigTerm)
	}
	// Signalling a nonexistent process is ESRCH; sig 0 checks us.
	m2 := New(0x10000, CodeAddr)
	if ret := m2.kill(999, sigTerm); ret != esrch {
		t.Errorf("kill(999) = %#x, want ESRCH", ret)
	}
	if ret := m2.kill(0, 0); ret != 0 {
		t.Errorf("kill(0, 0) = %#x, want 0", ret)
	}
}

func TestSignalDeliveryAndSigreturn(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const (
		handler = 0x5000
		actAddr = 0x3000
	)
	m.CPU.PC = 0x2000 // the instruction after the sending ecall
	m.CPU.SetReg(2, 0x8000)
	m.CPU.SetReg(1, 0x1111)  // ra to save
	m.CPU.SetReg(10, 0x2222) // a0: replaced by the syscall result in the frame
	m.CPU.SetReg(11, 0x3333)
	m.CPU.SetReg(18, 0x4444) // s2
	writeAction(t, m, actAddr, sigAction{handler: handler})
	if ret := m.rtSigaction(sigUsr1, actAddr, 0, 8); ret != 0 {
		t.Fatalf("sigaction = %#x", ret)
	}
	if ret := m.kill(int64(m.pidVal()), sigUsr1); ret != 0 {
		t.Fatalf("kill = %#x", ret)
	}
	frame := m.CPU.Reg(2)
	if frame >= 0x8000 || frame%16 != 0 {
		t.Fatalf("frame sp = %#x, want 16-aligned below 0x8000", frame)
	}
	if m.CPU.PC != handler {
		t.Errorf("pc = %#x, want handler %#x", m.CPU.PC, handler)
	}
	if got := m.CPU.Reg(10); got != sigUsr1 {
		t.Errorf("a0 = %d, want signal number", got)
	}
	if got := m.CPU.Reg(11); got != frame {
		t.Errorf("a1 = %#x, want &siginfo = frame", got)
	}
	if got := m.CPU.Reg(12); got != frame+sigUC {
		t.Errorf("a2 = %#x, want &ucontext", got)
	}
	if got := m.CPU.Reg(1); got != frame+sigTrampOffset {
		t.Errorf("ra = %#x, want trampoline", got)
	}
	// The trampoline is addi a7, zero, 139; ecall.
	w, err := m.Mem.ReadUint32(frame + sigTrampOffset)
	if err != nil {
		t.Fatal(err)
	}
	if want := cpu.EncodeI(0x13, 17, 0, 0, SysRtSigreturn); w != want {
		t.Errorf("trampoline[0] = %#x, want %#x", w, want)
	}
	// siginfo: signo at 0, pid at 16.
	if v, _ := m.Mem.ReadUint32(frame); v != sigUsr1 {
		t.Errorf("si_signo = %d, want %d", v, sigUsr1)
	}
	if v, _ := m.Mem.ReadUint32(frame + 16); v != 1 {
		t.Errorf("si_pid = %d, want 1", v)
	}
	// Saved context in the ucontext mcontext: pc, ra, sp, a0, s2.
	mc := frame + sigUC + sigUCMctx
	if v, _ := m.Mem.ReadUint64(mc); v != 0x2000 {
		t.Errorf("saved pc = %#x, want 0x2000", v)
	}
	if v, _ := m.Mem.ReadUint64(mc + 1*8); v != 0x1111 {
		t.Errorf("saved ra = %#x, want 0x1111", v)
	}
	if v, _ := m.Mem.ReadUint64(mc + 2*8); v != 0x8000 {
		t.Errorf("saved sp = %#x, want 0x8000", v)
	}
	if v, _ := m.Mem.ReadUint64(mc + 10*8); v != 0 {
		t.Errorf("saved a0 = %#x, want kill's return value 0", v)
	}
	if v, _ := m.Mem.ReadUint64(mc + 18*8); v != 0x4444 {
		t.Errorf("saved s2 = %#x, want 0x4444", v)
	}
	// The signal is blocked while its handler runs.
	if m.sigMask&sigBit(sigUsr1) == 0 {
		t.Error("SIGUSR1 not blocked inside its handler")
	}
	// Simulate the handler: clobber registers, then return through
	// the trampoline — sp still points at the frame.
	m.CPU.SetReg(18, 0x9999)
	m.CPU.SetReg(10, 0x8888)
	m.rtSigreturn()
	if m.CPU.PC != 0x2000 {
		t.Errorf("resumed pc = %#x, want 0x2000", m.CPU.PC)
	}
	if got := m.CPU.Reg(2); got != 0x8000 {
		t.Errorf("resumed sp = %#x, want 0x8000", got)
	}
	if got := m.CPU.Reg(18); got != 0x4444 {
		t.Errorf("resumed s2 = %#x, want 0x4444", got)
	}
	if got := m.CPU.Reg(10); got != 0 {
		t.Errorf("resumed a0 = %#x, want 0 (kill's result)", got)
	}
	if m.sigMask&sigBit(sigUsr1) != 0 {
		t.Error("SIGUSR1 still blocked after sigreturn")
	}
}

func TestBlockedSignalDeliveredOnUnblock(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const (
		handler = 0x5000
		actAddr = 0x3000
		setAddr = 0x3100
	)
	m.CPU.PC = 0x2000
	m.CPU.SetReg(2, 0x8000)
	writeAction(t, m, actAddr, sigAction{handler: handler})
	m.rtSigaction(sigUsr2, actAddr, 0, 8)
	if err := m.Mem.WriteUint64(setAddr, sigBit(sigUsr2)); err != nil {
		t.Fatal(err)
	}
	m.rtSigprocmask(0, setAddr, 0, 8) // block
	m.kill(int64(m.pidVal()), sigUsr2)
	if m.CPU.PC != 0x2000 {
		t.Fatal("blocked signal was delivered")
	}
	// Unblocking delivers it on the spot.
	if ret := m.rtSigprocmask(1 /* SIG_UNBLOCK */, setAddr, 0, 8); ret != 0 {
		t.Fatalf("unblock = %#x", ret)
	}
	if m.CPU.PC != handler {
		t.Errorf("pc = %#x, want handler after unblock", m.CPU.PC)
	}
	if got := m.CPU.Reg(10); got != sigUsr2 {
		t.Errorf("a0 = %d, want SIGUSR2", got)
	}
	if m.sigPending&sigBit(sigUsr2) != 0 {
		t.Error("signal still pending after delivery")
	}
}
