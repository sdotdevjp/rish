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

func TestAddiwSignExtends(t *testing.T) {
	prog := []uint32{
		EncodeI(0x13, 10, 0, 0, -1),  // addi a0, zero, -1
		EncodeI(0x1b, 11, 0, 10, 1),  // addiw a1, a0, 1 -> 0
		EncodeI(0x1b, 12, 0, 0, -1),  // addiw a2, zero, -1 -> 0xffffffffffffffff
		EncodeI(0x13, 13, 0, 0, 1),   // addi a3, zero, 1
		EncodeI(0x1b, 14, 1, 13, 31), // slliw a4, a3, 31 -> sign-extended 0xffffffff80000000
	}
	c, _ := run(t, prog, 1024)
	if got := c.Reg(11); got != 0 {
		t.Errorf("a1 = %#x, want 0", got)
	}
	if got := c.Reg(12); got != ^uint64(0) {
		t.Errorf("a2 = %#x, want all ones", got)
	}
	if got := c.Reg(14); got != 0xffffffff80000000 {
		t.Errorf("a4 = %#x, want 0xffffffff80000000", got)
	}
}

func TestAddwWrapsAt32Bits(t *testing.T) {
	prog := []uint32{
		EncodeI(0x1b, 10, 0, 0, -1),     // addiw a0, zero, -1 (0xffffffff)
		EncodeI(0x13, 11, 0, 0, 1),      // addi a1, zero, 1
		EncodeR(0x3b, 12, 0, 10, 11, 0), // addw a2, a0, a1 -> 0
	}
	c, _ := run(t, prog, 1024)
	if got := c.Reg(12); got != 0 {
		t.Errorf("a2 = %#x, want 0", got)
	}
}

func TestMulDiv(t *testing.T) {
	prog := []uint32{
		EncodeI(0x13, 10, 0, 0, -7),     // addi a0, zero, -7
		EncodeI(0x13, 11, 0, 0, 2),      // addi a1, zero, 2
		EncodeR(0x33, 12, 0, 10, 11, 1), // mul a2, a0, a1 -> -14
		EncodeR(0x33, 13, 4, 10, 11, 1), // div a3, a0, a1 -> -3
		EncodeR(0x33, 14, 6, 10, 11, 1), // rem a4, a0, a1 -> -1
		EncodeR(0x33, 15, 4, 10, 0, 1),  // div a5, a0, zero -> -1
		EncodeR(0x33, 16, 6, 10, 0, 1),  // rem a6, a0, zero -> -7
		EncodeR(0x33, 17, 0, 10, 11, 1), // mul a7, a0, a1 (funct3=0 via MUL) -> -14
		EncodeR(0x3b, 18, 4, 10, 11, 1), // divw s2, a0, a1 -> -3
		EncodeR(0x3b, 19, 5, 10, 0, 1),  // divuw s3, a0, zero -> -1
		EncodeR(0x33, 20, 1, 10, 10, 1), // mulh s4, a0, a0 -> 0 (49 fits in low bits)
		EncodeR(0x33, 21, 3, 15, 15, 1), // mulhu s5, a5, a5 -> 2^64-2
		EncodeR(0x33, 22, 7, 10, 11, 1), // remu s6, a0, a1 -> huge % 2 = 1
	}
	c, _ := run(t, prog, 1024)
	checks := map[uint]uint64{
		12: 0xfffffffffffffff2, // -14
		13: 0xfffffffffffffffd, // -3
		14: 0xffffffffffffffff, // -1
		15: 0xffffffffffffffff, // div by zero
		16: 0xfffffffffffffff9, // -7
		17: 0xfffffffffffffff2, // -14
		18: 0xfffffffffffffffd, // -3
		19: 0xffffffffffffffff, // divuw by zero
		20: 0,
		21: 0xfffffffffffffffe, // mulhu high bits
		22: 1,
	}
	for reg, want := range checks {
		if got := c.Reg(reg); got != want {
			t.Errorf("x%d = %#x, want %#x", reg, got, want)
		}
	}
}

func TestCompressedInstructions(t *testing.T) {
	mem := memory.New(4096)
	put16 := func(addr uint64, w uint16) {
		if err := mem.WriteBytes(addr, []byte{byte(w), byte(w >> 8)}); err != nil {
			t.Fatal(err)
		}
	}
	put16(0, 0x0020)                                                         // c.addi4spn x8, sp, 8
	put16(2, 0x451d)                                                         // c.li a0, 7
	put16(4, 0xc02a)                                                         // c.swsp a0, 0(sp)
	put16(6, 0x4582)                                                         // c.lwsp a1, 0(sp)
	put16(8, 0xa019)                                                         // c.j +6 -> 14
	put16(10, 0x4635)                                                        // c.li a1, 99 (skipped)
	put16(12, 0x0001)                                                        // c.nop (skipped)
	if err := mem.WriteUint32(14, EncodeI(0x13, 12, 0, 11, 1)); err != nil { // addi a2, a1, 1 at a 2-mod-4 address
		t.Fatal(err)
	}
	put16(18, 0x9002) // c.ebreak

	c := New(0)
	c.SetReg(2, 1024) // sp
	for {
		kind, err := c.Step(mem)
		if err != nil {
			t.Fatal(err)
		}
		if kind == Ebreak {
			break
		}
	}
	if got := c.Reg(8); got != 1032 {
		t.Errorf("x8 = %d, want 1032 (sp+8)", got)
	}
	if got := c.Reg(10); got != 7 {
		t.Errorf("a0 = %d, want 7", got)
	}
	if got := c.Reg(11); got != 7 {
		t.Errorf("a1 = %d, want 7 (c.j should have skipped the c.li 99)", got)
	}
	if got := c.Reg(12); got != 8 {
		t.Errorf("a2 = %d, want 8", got)
	}
	stored, err := mem.ReadUint32(1024)
	if err != nil {
		t.Fatal(err)
	}
	if stored != 7 {
		t.Errorf("mem[sp] = %d, want 7", stored)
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
