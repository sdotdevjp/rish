package cpu

import (
	"testing"

	"github.com/sdotdevjp/rish/internal/memory"
)

func run(t *testing.T, words []uint32, memSize int) (*CPU, *memory.Memory) {
	t.Helper()
	mem := memory.New(memSize)
	for i, w := range words {
		if err := mem.WriteUint32(uint64(i*4), w); err != nil {
			t.Fatal(err)
		}
	}
	c := New(0)
	for range words {
		kind, err := c.Step(mem)
		if err != nil {
			t.Fatal(err)
		}
		if kind != Continue {
			t.Fatalf("unexpected step result: %v", kind)
		}
	}
	return c, mem
}

func TestAddiAndAdd(t *testing.T) {
	prog := []uint32{
		EncodeI(0x13, 10, 0, 0, 40),     // addi a0, zero, 40
		EncodeI(0x13, 11, 0, 0, 2),      // addi a1, zero, 2
		EncodeR(0x33, 12, 0, 10, 11, 0), // add a2, a0, a1
	}
	c, _ := run(t, prog, 1024)
	if got := c.Reg(12); got != 42 {
		t.Errorf("a2 = %d, want 42", got)
	}
}

func TestX0IsHardwiredToZero(t *testing.T) {
	prog := []uint32{EncodeI(0x13, 0, 0, 0, 7)} // addi zero, zero, 7
	c, _ := run(t, prog, 1024)
	if got := c.Reg(0); got != 0 {
		t.Errorf("x0 = %d, want 0", got)
	}
}

func TestStoreAndLoadRoundtrip(t *testing.T) {
	prog := []uint32{
		EncodeI(0x13, 10, 0, 0, 42),  // addi a0, zero, 42
		EncodeS(0x23, 3, 0, 10, 100), // sd a0, 100(zero)
		EncodeI(0x03, 11, 3, 0, 100), // ld a1, 100(zero)
	}
	c, _ := run(t, prog, 1024)
	if got := c.Reg(11); got != 42 {
		t.Errorf("a1 = %d, want 42", got)
	}
}

func TestEcallIsReportedToTheOuterLoop(t *testing.T) {
	mem := memory.New(1024)
	if err := mem.WriteUint32(0, EncodeEcall()); err != nil {
		t.Fatal(err)
	}
	c := New(0)
	kind, err := c.Step(mem)
	if err != nil {
		t.Fatal(err)
	}
	if kind != Ecall {
		t.Errorf("kind = %v, want Ecall", kind)
	}
	if c.PC != 4 {
		t.Errorf("pc = %d, want 4", c.PC)
	}
}
