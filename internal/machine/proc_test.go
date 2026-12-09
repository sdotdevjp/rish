package machine

import (
	"encoding/binary"
	"testing"

	"github.com/sdotdevjp/rish/internal/cpu"
)

// encodeB builds a B-type branch instruction word.
func encodeB(funct3, rs1, rs2 uint32, imm int32) uint32 {
	u := uint32(imm)
	return ((u >> 12 & 1) << 31) | ((u >> 5 & 0x3f) << 25) |
		(rs2 << 20) | (rs1 << 15) | (funct3 << 12) |
		((u >> 1 & 0xf) << 8) | ((u >> 11 & 1) << 7) | 0x63
}

func loadWords(t *testing.T, m *Machine, words []uint32) {
	t.Helper()
	for i, w := range words {
		if err := m.Mem.WriteUint32(CodeAddr+uint64(i*4), w); err != nil {
			t.Fatal(err)
		}
	}
}

// cloneTestProgram forks; the child exits with code 7 and the
// parent wait4s for it. In exitWithStatus mode the parent exits
// with the reaped status's exit-code byte (want 7); otherwise it
// exits with wait4's return value, the child pid (want 2).
func cloneTestProgram(exitWithStatus bool) []uint32 {
	const (
		statusAddr = 0x3000
		childIdx   = 15
	)
	prog := []uint32{
		cpu.EncodeI(0x13, 17, 0, 0, SysClone), // addi a7, zero, 220
		cpu.EncodeI(0x13, 10, 0, 0, 17),       // addi a0, zero, 17 (SIGCHLD)
		cpu.EncodeI(0x13, 11, 0, 0, 0),        // addi a1, zero, 0 (same stack)
		cpu.EncodeEcall(),                     // clone
		encodeB(0, 10, 0, (childIdx-4)*4),     // beq a0, zero, child
		cpu.EncodeI(0x13, 17, 0, 0, SysWait4), // parent: addi a7, zero, 260
		cpu.EncodeI(0x13, 10, 0, 0, -1),       // addi a0, zero, -1 (any child)
		cpu.EncodeU(0x37, 11, statusAddr>>12), // lui a1, statusAddr>>12
		cpu.EncodeI(0x13, 12, 0, 0, 0),        // addi a2, zero, 0
		cpu.EncodeEcall(),                     // wait4
	}
	if exitWithStatus {
		prog = append(prog,
			cpu.EncodeI(0x03, 10, 2, 11, 0), // lw a0, 0(a1)
			cpu.EncodeI(0x13, 10, 5, 10, 8), // srli a0, a0, 8
		)
	} else {
		prog = append(prog,
			cpu.EncodeI(0x13, 0, 0, 0, 0), // nop (keeps the child at childIdx)
			cpu.EncodeI(0x13, 0, 0, 0, 0), // nop
		)
	}
	prog = append(prog,
		cpu.EncodeI(0x13, 17, 0, 0, SysExit), // addi a7, zero, 93
		cpu.EncodeEcall(),                    // exit(a0)
		cpu.EncodeEcall(),                    // padding (never reached)
		// child:
		cpu.EncodeI(0x13, 10, 0, 0, 7),       // addi a0, zero, 7
		cpu.EncodeI(0x13, 17, 0, 0, SysExit), // addi a7, zero, 93
		cpu.EncodeEcall(),                    // exit(7)
	)
	return prog
}

func TestCloneChildRunsAndWait4ReapsStatus(t *testing.T) {
	m := New(0x10000, CodeAddr)
	loadWords(t, m, cloneTestProgram(true))
	if err := m.Run(100_000); err != nil {
		t.Fatal(err)
	}
	if m.ExitCode == nil || *m.ExitCode != 7 {
		t.Errorf("exit code = %v, want 7 (the child's exit code, via wait4 status)", m.ExitCode)
	}
}

func TestCloneReturnsChildPidToParent(t *testing.T) {
	m := New(0x10000, CodeAddr)
	loadWords(t, m, cloneTestProgram(false))
	if err := m.Run(100_000); err != nil {
		t.Fatal(err)
	}
	if m.ExitCode == nil || *m.ExitCode != 2 {
		t.Errorf("exit code = %v, want 2 (the first child pid, from wait4)", m.ExitCode)
	}
}

func TestWait4WithoutChildrenIsECHILD(t *testing.T) {
	m := New(0x10000, CodeAddr)
	if got := m.wait4(^uint64(0), 0, 0); got != echild {
		t.Errorf("wait4 = %#x, want ECHILD (%#x)", got, echild)
	}
}

func TestPipe2WriteReadAndEOF(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const (
		fdsAddr  = 0x3000
		dataAddr = 0x4000
	)
	if ret := m.pipe2(fdsAddr, 0); ret != 0 {
		t.Fatalf("pipe2 = %#x, want 0", ret)
	}
	raw, err := m.Mem.ReadUint64(fdsAddr)
	if err != nil {
		t.Fatal(err)
	}
	rfd := uint64(uint32(raw))
	wfd := uint64(uint32(raw >> 32))
	if rfd != 3 || wfd != 4 {
		t.Fatalf("pipe fds = %d, %d, want 3, 4", rfd, wfd)
	}
	if err := m.Mem.WriteBytes(dataAddr, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	if n := m.writeFd(wfd, dataAddr, 5); n != 5 {
		t.Fatalf("write = %d, want 5", n)
	}
	buf := make([]byte, 8)
	got := m.readFd(rfd, dataAddr+0x100, 8)
	if got != 5 {
		t.Fatalf("read = %d, want 5", got)
	}
	if err := m.Mem.ReadBytes(dataAddr+0x100, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf[:5]) != "hello" {
		t.Errorf("read data = %q, want %q", buf[:5], "hello")
	}
	// With the write end closed, a drained pipe reads EOF.
	if ret := m.closeFd(wfd); ret != 0 {
		t.Fatalf("close write end = %#x, want 0", ret)
	}
	if n := m.readFd(rfd, dataAddr, 8); n != 0 {
		t.Errorf("read at EOF = %d, want 0", n)
	}
	// With every read end closed, a write is EPIPE. Rebuild the
	// write end's state by hand: a fresh pipe whose reader closes.
	if ret := m.pipe2(fdsAddr, 0); ret != 0 {
		t.Fatalf("pipe2 = %#x, want 0", ret)
	}
	raw, _ = m.Mem.ReadUint64(fdsAddr)
	rfd2 := uint64(uint32(raw))
	wfd2 := uint64(uint32(raw >> 32))
	_ = binary.LittleEndian
	if ret := m.closeFd(rfd2); ret != 0 {
		t.Fatalf("close read end = %#x, want 0", ret)
	}
	if n := m.writeFd(wfd2, dataAddr, 1); n != epipe {
		t.Errorf("write with no readers = %#x, want EPIPE (%#x)", n, epipe)
	}
}
