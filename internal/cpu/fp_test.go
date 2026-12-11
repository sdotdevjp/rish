package cpu

import (
	"math"
	"testing"

	"github.com/sdotdevjp/rish/internal/memory"
)

// runFP loads prog at address 0, presets the FP registers from init
// (register number -> raw bits), steps len(prog) times and returns
// the CPU.
func runFP(t *testing.T, prog []uint32, init map[uint]uint64) *CPU {
	t.Helper()
	mem := memory.New(4096)
	for i, w := range prog {
		if err := mem.WriteUint32(uint64(i*4), w); err != nil {
			t.Fatal(err)
		}
	}
	c := New(0)
	for r, v := range init {
		c.FRegs[r] = v
	}
	for range prog {
		if _, err := c.Step(mem); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

func d(f float64) uint64 { return math.Float64bits(f) }
func s(f float32) uint64 { return box32(f) }
func opFP(rd, rm, rs1, rs2, funct7 uint32) uint32 {
	return EncodeR(0x53, rd, rm, rs1, rs2, funct7)
}

func TestFPDoubleArithmetic(t *testing.T) {
	c := runFP(t, []uint32{
		opFP(10, 7, 8, 9, 0x01),  // fadd.d f10, f8, f9 (rm=dyn)
		opFP(11, 7, 8, 9, 0x05),  // fsub.d
		opFP(12, 7, 8, 9, 0x09),  // fmul.d
		opFP(13, 7, 8, 9, 0x0d),  // fdiv.d
		opFP(14, 7, 10, 0, 0x2d), // fsqrt.d f14, f10
	}, map[uint]uint64{8: d(3.5), 9: d(1.25)})
	for reg, want := range map[uint]float64{10: 4.75, 11: 2.25, 12: 4.375, 13: 2.8, 14: math.Sqrt(4.75)} {
		if got := math.Float64frombits(c.FRegs[reg]); got != want {
			t.Errorf("f%d = %v, want %v", reg, got, want)
		}
	}
}

func TestFPSingleArithmeticAndBoxing(t *testing.T) {
	c := runFP(t, []uint32{
		opFP(10, 7, 8, 9, 0x00), // fadd.s f10, f8, f9
	}, map[uint]uint64{8: s(2.5), 9: s(0.5)})
	if got := c.FRegs[10]; got != 0xffffffff40400000 { // 3.0f, NaN-boxed
		t.Errorf("f10 = %#x, want 0xffffffff40400000", got)
	}
}

func TestFPUnboxedSingleOperandIsCanonicalNaN(t *testing.T) {
	// f8 holds 1.5f in its low bits but is not NaN-boxed, so an S
	// operation must read it as the canonical NaN.
	c := runFP(t, []uint32{
		opFP(10, 7, 8, 9, 0x00), // fadd.s f10, f8, f9
	}, map[uint]uint64{8: 0x3fc00000, 9: s(0.5)})
	if got := c.FRegs[10]; got != 0xffffffff7fc00000 {
		t.Errorf("f10 = %#x, want boxed canonical NaN 0xffffffff7fc00000", got)
	}
}

func TestFPDivByZeroAndSqrtOfNegative(t *testing.T) {
	c := runFP(t, []uint32{
		opFP(10, 7, 8, 9, 0x0d),  // fdiv.d f10, f8, f9: 1/0 = +Inf
		opFP(11, 7, 9, 9, 0x0d),  // fdiv.d f11, f9, f9: 0/0 = canonical NaN
		opFP(12, 7, 8, 0, 0x2d),  // fsqrt.d f12, f8 -> replaced below
		opFP(13, 7, 14, 0, 0x2d), // fsqrt.d f13, f14: sqrt(-1) = canonical NaN
	}, map[uint]uint64{8: d(1), 9: d(0), 14: d(-1)})
	if got := c.FRegs[10]; got != 0x7ff0000000000000 {
		t.Errorf("f10 = %#x, want +Inf", got)
	}
	if got := c.FRegs[11]; got != canonNaNF64 {
		t.Errorf("f11 = %#x, want canonical NaN", got)
	}
	if got := c.FRegs[13]; got != canonNaNF64 {
		t.Errorf("f13 = %#x, want canonical NaN", got)
	}
}

func TestFPConvertFloatInt(t *testing.T) {
	c := runFP(t, []uint32{
		opFP(10, 1, 8, 0, 0x61),  // fcvt.w.d a0, f8, rtz: 35.9 -> 35
		opFP(11, 1, 9, 0, 0x61),  // fcvt.w.d a1, f9, rtz: -35.9 -> -35
		opFP(12, 0, 8, 0, 0x61),  // fcvt.w.d a2, f8, rne: 35.9 -> 36
		opFP(13, 7, 10, 0, 0x69), // fcvt.d.w f13, a0: 35 -> 35.0
		opFP(14, 1, 15, 0, 0x61), // fcvt.w.d a4, f15, rtz: 1e300 saturates
		opFP(16, 1, 17, 0, 0x61), // fcvt.w.d a6, f17, rtz: NaN -> MaxInt32
		opFP(18, 1, 19, 3, 0x61), // fcvt.lu.d s2, f19, rtz: -1 -> 0
	}, map[uint]uint64{8: d(35.9), 9: d(-35.9), 15: d(1e300), 17: d(math.NaN()), 19: d(-1)})
	if got := c.Reg(10); got != 35 {
		t.Errorf("a0 = %d, want 35", got)
	}
	if got := int64(c.Reg(11)); got != -35 {
		t.Errorf("a1 = %d, want -35", got)
	}
	if got := c.Reg(12); got != 36 {
		t.Errorf("a2 = %d, want 36", got)
	}
	if got := math.Float64frombits(c.FRegs[13]); got != 35 {
		t.Errorf("f13 = %v, want 35", got)
	}
	if got := c.Reg(14); got != math.MaxInt32 {
		t.Errorf("a4 = %#x, want MaxInt32", got)
	}
	if got := c.Reg(16); got != math.MaxInt32 {
		t.Errorf("a6 = %#x, want MaxInt32 (NaN)", got)
	}
	if got := c.Reg(18); got != 0 {
		t.Errorf("s2 = %d, want 0", got)
	}
}

func TestFPConvertBetweenFormats(t *testing.T) {
	c := runFP(t, []uint32{
		opFP(10, 7, 8, 1, 0x20), // fcvt.s.d f10, f8, dyn
		opFP(11, 1, 8, 1, 0x20), // fcvt.s.d f11, f8, rtz
		opFP(12, 7, 9, 0, 0x21), // fcvt.d.s f12, f9
	}, map[uint]uint64{8: d(1.1), 9: s(0.5)})
	if got := c.FRegs[10]; got != 0xffffffff3f8ccccd { // 1.1f, RNE
		t.Errorf("f10 = %#x, want 0xffffffff3f8ccccd", got)
	}
	if got := c.FRegs[11]; got != 0xffffffff3f8ccccc { // 1.1f, RTZ
		t.Errorf("f11 = %#x, want 0xffffffff3f8ccccc", got)
	}
	if got := math.Float64frombits(c.FRegs[12]); got != 0.5 {
		t.Errorf("f12 = %v, want 0.5", got)
	}
}

func TestFPCompareSignMinMax(t *testing.T) {
	c := runFP(t, []uint32{
		opFP(10, 2, 8, 9, 0x51),  // feq.d a0, f8, f9 -> 0
		opFP(11, 1, 8, 9, 0x51),  // flt.d a1, f8, f9 -> 1 (-3.5 < 1.25)
		opFP(12, 0, 9, 8, 0x51),  // fle.d a2, f9, f8 -> 0 (1.25 > -3.5)
		opFP(13, 0, 8, 0, 0x11),  // fsgnj.d f13, f8, zero: |3.5|... f8 is -3.5 -> 3.5
		opFP(14, 1, 8, 0, 0x11),  // fsgnjn.d f14, f8, zero: -(-3.5) sign -> 3.5? see below
		opFP(15, 0, 8, 9, 0x15),  // fmin.d f15, f8, f9
		opFP(16, 1, 8, 9, 0x15),  // fmax.d f16, f8, f9
		opFP(17, 0, 18, 9, 0x15), // fmin.d f17, f18(NaN), f9 -> f9
	}, map[uint]uint64{8: d(-3.5), 9: d(1.25), 18: d(math.NaN())})
	if c.Reg(10) != 0 || c.Reg(11) != 1 || c.Reg(12) != 0 {
		t.Errorf("cmp = %d,%d,%d, want 0,1,0", c.Reg(10), c.Reg(11), c.Reg(12))
	}
	if got := math.Float64frombits(c.FRegs[13]); got != 3.5 {
		t.Errorf("f13 (fsgnj) = %v, want 3.5", got)
	}
	if got := math.Float64frombits(c.FRegs[15]); got != -3.5 {
		t.Errorf("f15 (fmin) = %v, want -3.5", got)
	}
	if got := math.Float64frombits(c.FRegs[16]); got != 1.25 {
		t.Errorf("f16 (fmax) = %v, want 1.25", got)
	}
	if got := math.Float64frombits(c.FRegs[17]); got != 1.25 {
		t.Errorf("f17 (fmin with NaN) = %v, want 1.25", got)
	}
}

func TestFPClassAndMove(t *testing.T) {
	c := runFP(t, []uint32{
		opFP(10, 1, 8, 0, 0x71),     // fclass.d a0, f8: +Inf -> 1<<7
		opFP(11, 1, 9, 0, 0x71),     // fclass.d a1, f9: -0 -> 1<<3
		opFP(12, 1, 10, 0, 0x71),    // fclass.d a2, f10... f10 not set yet; use f18 below
		opFP(13, 0, 8, 0, 0x71),     // fmv.x.d a3, f8
		EncodeI(0x13, 20, 0, 0, 42), // addi s4, zero, 42
		opFP(14, 0, 20, 0, 0x79),    // fmv.d.x f14, s4
		opFP(15, 0, 20, 0, 0x78),    // fmv.w.x f15, s4 (NaN-boxed)
	}, map[uint]uint64{8: d(math.Inf(1)), 9: d(math.Copysign(0, -1))})
	if got := c.Reg(10); got != 1<<7 {
		t.Errorf("a0 = %#x, want 1<<7 (+Inf class)", got)
	}
	if got := c.Reg(11); got != 1<<3 {
		t.Errorf("a1 = %#x, want 1<<3 (-0 class)", got)
	}
	if got := c.Reg(13); got != 0x7ff0000000000000 {
		t.Errorf("a3 = %#x, want +Inf bits", got)
	}
	if got := c.FRegs[14]; got != 42 {
		t.Errorf("f14 = %#x, want 42", got)
	}
	if got := c.FRegs[15]; got != 0xffffffff0000002a {
		t.Errorf("f15 = %#x, want NaN-boxed 42", got)
	}
	// Quiet NaN class, checked separately.
	c2 := runFP(t, []uint32{opFP(10, 1, 8, 0, 0x71)}, map[uint]uint64{8: d(math.NaN())})
	if got := c2.Reg(10); got != 1<<9 {
		t.Errorf("fclass(NaN) = %#x, want 1<<9", got)
	}
}

// csr builds a CSR instruction (SYSTEM, funct3 != 0): the csr number
// goes in the immediate field, as EncodeI places it.
func csr(rd, funct3, rs1, num uint32) uint32 {
	return EncodeI(0x73, rd, funct3, rs1, int32(num))
}

func TestFCSRAndDynamicRounding(t *testing.T) {
	mem := memory.New(4096)
	prog := []uint32{
		EncodeI(0x13, 10, 0, 0, 1),  // addi a0, zero, 1 (RTZ)
		csr(11, 1, 10, csrFRM),      // csrrw a1, frm, a0: fsrm; a1 = old frm (0)
		csr(12, 2, 0, csrFRM),       // csrrs a2, frm, zero: frrm; a2 = 1, no write
		EncodeI(0x13, 13, 0, 0, 31), // addi a3, zero, 31
		csr(0, 2, 13, csrFFlags),    // csrrs zero, fflags, a3: csrs fflags, a3
		csr(14, 0, 0, 0),            // (placeholder, replaced below)
	}
	prog[5] = csr(14, 2, 0, csrFCSR) // csrrs a4, fcsr, zero: a4 = frm<<5 | fflags
	for i, w := range prog {
		if err := mem.WriteUint32(uint64(i*4), w); err != nil {
			t.Fatal(err)
		}
	}
	c := New(0)
	for range prog {
		if _, err := c.Step(mem); err != nil {
			t.Fatal(err)
		}
	}
	if c.Reg(11) != 0 {
		t.Errorf("a1 (old frm) = %d, want 0", c.Reg(11))
	}
	if c.Reg(12) != 1 || c.FRM != 1 {
		t.Errorf("a2 = %d, frm = %d, want 1, 1", c.Reg(12), c.FRM)
	}
	if c.FFlags != 31 {
		t.Errorf("fflags = %d, want 31", c.FFlags)
	}
	if c.Reg(14) != 1<<5|31 {
		t.Errorf("a4 (fcsr) = %#x, want %#x", c.Reg(14), uint64(1<<5|31))
	}
	// With frm=RTZ, a dynamic-mode conversion truncates: 35.9 -> 35.
	c.FRegs[8] = d(35.9)
	if err := mem.WriteUint32(64, opFP(15, 7, 8, 0, 0x61)); err != nil { // fcvt.w.d a5, f8, dyn
		t.Fatal(err)
	}
	c.PC = 64
	if _, err := c.Step(mem); err != nil {
		t.Fatal(err)
	}
	if c.Reg(15) != 35 {
		t.Errorf("a5 = %d, want 35 (frm=RTZ via dyn)", c.Reg(15))
	}
}

func TestFPFusedMultiplyAdd(t *testing.T) {
	enc := func(opcode, rd, rm, rs1, rs2, rs3 uint32) uint32 {
		return rs3<<27 | 1<<25 | rs2<<20 | rs1<<15 | rm<<12 | rd<<7 | opcode // fmt=D
	}
	c := runFP(t, []uint32{
		enc(0x43, 11, 7, 8, 9, 10), // fmadd.d f11, f8, f9, f10: 2*3+4 = 10
		enc(0x47, 12, 7, 8, 9, 10), // fmsub.d: 2*3-4 = 2
		enc(0x4b, 13, 7, 8, 9, 10), // fnmsub.d: -2*3+4 = -2
		enc(0x4f, 14, 7, 8, 9, 10), // fnmadd.d: -2*3-4 = -10
	}, map[uint]uint64{8: d(2), 9: d(3), 10: d(4)})
	for reg, want := range map[uint]float64{11: 10, 12: 2, 13: -2, 14: -10} {
		if got := math.Float64frombits(c.FRegs[reg]); got != want {
			t.Errorf("f%d = %v, want %v", reg, got, want)
		}
	}
}
