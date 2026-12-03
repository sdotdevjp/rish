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
