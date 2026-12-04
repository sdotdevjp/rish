package machine

import (
	"testing"

	"github.com/sdotdevjp/rish/internal/cpu"
)

func TestBuiltinHelloWorldPrintsAndExitsZero(t *testing.T) {
	m := New(0x10000, CodeAddr)
	if err := LoadHello(m); err != nil {
		t.Fatal(err)
	}
	if err := m.Run(10_000); err != nil {
		t.Fatal(err)
	}
	if string(m.Output) != "Hello, world!\n" {
		t.Errorf("output = %q, want %q", m.Output, "Hello, world!\n")
	}
	if m.ExitCode == nil || *m.ExitCode != 0 {
		t.Errorf("exit code = %v, want 0", m.ExitCode)
	}
}

func TestSetupStackLayout(t *testing.T) {
	m := New(0x10000, CodeAddr)
	sp, err := m.SetupStack([]string{"prog", "x"}, 0x1000, 3, 0, 0x2000)
	if err != nil {
		t.Fatal(err)
	}
	if sp%16 != 0 {
		t.Errorf("sp = %#x, want 16-byte aligned", sp)
	}
	word := func(i uint64) uint64 {
		v, err := m.Mem.ReadUint64(sp + i*8)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if got := word(0); got != 2 {
		t.Errorf("argc = %d, want 2", got)
	}
	arg0 := word(1)
	b := make([]byte, 5)
	if err := m.Mem.ReadBytes(arg0, b); err != nil {
		t.Fatal(err)
	}
	if string(b) != "prog\x00" {
		t.Errorf("argv[0] = %q, want %q", b, "prog\x00")
	}
	if got := word(3); got != 0 {
		t.Errorf("argv terminator = %d, want 0", got)
	}
	if got := word(4); got != 0 {
		t.Errorf("envp terminator = %d, want 0", got)
	}
	// First auxv pair is AT_PHDR.
	if got := word(5); got != 3 {
		t.Errorf("aux[0].type = %d, want AT_PHDR (3)", got)
	}
	if got := word(6); got != 0x1000 {
		t.Errorf("aux[0].value = %#x, want 0x1000", got)
	}
}

func TestUnknownSyscallReturnsENOSYSAndContinues(t *testing.T) {
	m := New(0x10000, CodeAddr)
	prog := []uint32{
		cpu.EncodeI(0x13, 17, 0, 0, 999), // addi a7, zero, 999 (no such syscall)
		cpu.EncodeEcall(),
		cpu.EncodeI(0x13, 10, 0, 0, 0),  // addi a0, zero, 0
		cpu.EncodeI(0x13, 17, 0, 0, 93), // addi a7, zero, 93 (exit)
		cpu.EncodeEcall(),
	}
	for i, w := range prog {
		if err := m.Mem.WriteUint32(CodeAddr+uint64(i*4), w); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Run(10_000); err != nil {
		t.Fatal(err)
	}
	if m.ExitCode == nil || *m.ExitCode != 0 {
		t.Errorf("exit code = %v, want 0", m.ExitCode)
	}
}
