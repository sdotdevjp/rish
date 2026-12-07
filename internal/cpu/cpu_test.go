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

func TestAtomicLRSCAndAMO(t *testing.T) {
	// Memory at 0x100 holds a word-sized counter starting at 5.
	// AMOADD.W adds 3 and reports the old value; LR.W/SC.W then
	// increments it once more; a second SC.W without a fresh LR fails.
	amo := func(funct5, rd, rs1, rs2, funct3 uint32) uint32 {
		return EncodeR(0x2f, rd, funct3, rs1, rs2, funct5<<2)
	}
	prog := []uint32{
		EncodeU(0x37, 10, 0),           // lui a0, 0 -> base register prep below
		EncodeI(0x13, 10, 0, 0, 0x100), // addi a0, zero, 0x100 (address)
		EncodeI(0x13, 11, 0, 0, 3),     // addi a1, zero, 3
		amo(0, 12, 10, 11, 2),          // amoadd.w a2, a1, (a0)
		amo(2, 13, 10, 0, 2),           // lr.w a3, (a0)
		EncodeI(0x13, 13, 0, 13, 1),    // addi a3, a3, 1
		amo(3, 14, 10, 13, 2),          // sc.w a4, a3, (a0)
		amo(3, 15, 10, 13, 2),          // sc.w a5, a3, (a0) (no reservation)
		amo(1, 16, 10, 11, 3),          // amoswap.d a6, a1, (a0)
	}
	mem := memory.New(1024)
	if err := mem.WriteUint32(0x100, 5); err != nil {
		t.Fatal(err)
	}
	c := New(0)
	for i, w := range prog {
		if err := mem.WriteUint32(uint64(i*4), w); err != nil {
			t.Fatal(err)
		}
	}
	for range prog {
		if _, err := c.Step(mem); err != nil {
			t.Fatal(err)
		}
	}
	if got := c.Reg(12); got != 5 {
		t.Errorf("amoadd.w old value = %d, want 5", got)
	}
	if got := c.Reg(14); got != 0 {
		t.Errorf("first sc.w result = %d, want 0 (success)", got)
	}
	if got := c.Reg(15); got != 1 {
		t.Errorf("second sc.w result = %d, want 1 (failure)", got)
	}
	if got := c.Reg(16); got != 9 {
		t.Errorf("amoswap.d old value = %d, want 9", got)
	}
	v, err := mem.ReadUint64(0x100)
	if err != nil {
		t.Fatal(err)
	}
	if v != 3 {
		t.Errorf("final memory = %d, want 3 (swapped in)", v)
	}
}

// setjmp saves the callee-saved FP registers with FSD and C.FSD and
// longjmp restores them with FLD and C.FLD; guests need those (and
// FLW's NaN-boxing) long before they need FP arithmetic.
func TestFPLoadStoreRoundtrip(t *testing.T) {
	mem := memory.New(4096)
	const bits1_5 = 0x3ff8000000000000 // 1.5 as a double
	if err := mem.WriteUint64(512, bits1_5); err != nil {
		t.Fatal(err)
	}
	if err := mem.WriteUint32(512+64, 0x3fc00000); err != nil { // 1.5f
		t.Fatal(err)
	}
	prog32 := []uint32{
		EncodeI(0x13, 10, 0, 0, 512), // addi a0, zero, 512
		EncodeI(0x07, 8, 3, 10, 0),   // fld f8, 0(a0)
		EncodeS(0x27, 3, 10, 8, 16),  // fsd f8, 16(a0)
	}
	for i, w := range prog32 {
		if err := mem.WriteUint32(uint64(i*4), w); err != nil {
			t.Fatal(err)
		}
	}
	// c.fsd f8, 32(a0) at 12, then c.fld f10, 32(a0) at 14.
	if err := mem.WriteUint16(12, 0xb100); err != nil {
		t.Fatal(err)
	}
	if err := mem.WriteUint16(14, 0x3108); err != nil {
		t.Fatal(err)
	}
	if err := mem.WriteUint32(16, EncodeI(0x07, 9, 3, 10, 16)); err != nil { // fld f9, 16(a0)
		t.Fatal(err)
	}
	if err := mem.WriteUint32(20, EncodeI(0x07, 11, 2, 10, 64)); err != nil { // flw f11, 64(a0)
		t.Fatal(err)
	}
	c := New(0)
	for range 7 {
		if _, err := c.Step(mem); err != nil {
			t.Fatal(err)
		}
	}
	if got := c.FRegs[8]; got != bits1_5 {
		t.Errorf("f8 = %#x, want %#x", got, uint64(bits1_5))
	}
	if got := c.FRegs[9]; got != bits1_5 {
		t.Errorf("f9 (fld after fsd) = %#x, want %#x", got, uint64(bits1_5))
	}
	if got := c.FRegs[10]; got != bits1_5 {
		t.Errorf("f10 (c.fld after c.fsd) = %#x, want %#x", got, uint64(bits1_5))
	}
	if got := c.FRegs[11]; got != 0xffffffff3fc00000 {
		t.Errorf("f11 (flw) = %#x, want NaN-boxed 0xffffffff3fc00000", got)
	}
	stored, err := mem.ReadUint64(512 + 32)
	if err != nil {
		t.Fatal(err)
	}
	if stored != bits1_5 {
		t.Errorf("c.fsd stored %#x, want %#x", stored, uint64(bits1_5))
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
