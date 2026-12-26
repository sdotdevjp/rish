package cpu

import (
	"math"
	"testing"

	"github.com/sdotdevjp/rish/internal/memory"
)

// Tests for the accrued fflags and for rounding modes applied to
// arithmetic (Day 25). runFP starts from a fresh CPU, so FFlags
// reads back exactly what the test's instructions raised.

// stepOne executes a single instruction at address 0 on c.
func stepOne(t *testing.T, c *CPU, insn uint32) {
	t.Helper()
	if err := stepErr(c, insn); err != nil {
		t.Fatal(err)
	}
}

func stepErr(c *CPU, insn uint32) error {
	mem := memory.New(4096)
	if err := mem.WriteUint32(0, insn); err != nil {
		return err
	}
	c.PC = 0
	_, err := c.Step(mem)
	return err
}

func TestFPFlagsDivideByZeroAndInvalid(t *testing.T) {
	c := runFP(t, []uint32{opFP(10, 7, 8, 9, 0x0d)}, // fdiv.d 1/0
		map[uint]uint64{8: d(1), 9: d(0)})
	if c.FFlags != flagDZ {
		t.Errorf("1/0 flags = %#x, want DZ only", c.FFlags)
	}
	c = runFP(t, []uint32{opFP(10, 7, 8, 9, 0x0d)}, // fdiv.d 0/0
		map[uint]uint64{8: d(0), 9: d(0)})
	if c.FFlags != flagNV {
		t.Errorf("0/0 flags = %#x, want NV only", c.FFlags)
	}
	if c.FRegs[10] != canonNaNF64 {
		t.Errorf("0/0 = %#x, want canonical NaN", c.FRegs[10])
	}
	// Inf - Inf and 0 * Inf are invalid too.
	c = runFP(t, []uint32{
		opFP(10, 7, 8, 8, 0x05), // fsub.d: Inf - Inf
		opFP(11, 7, 9, 8, 0x09), // fmul.d: 0 * Inf
	}, map[uint]uint64{8: d(math.Inf(1)), 9: d(0)})
	if c.FFlags != flagNV {
		t.Errorf("Inf-Inf / 0*Inf flags = %#x, want NV", c.FFlags)
	}
	// sqrt(-1) is invalid; sqrt(4) is exact and raises nothing more.
	c = runFP(t, []uint32{
		opFP(10, 7, 8, 0, 0x2d), // fsqrt.d -1
		opFP(11, 7, 9, 0, 0x2d), // fsqrt.d 4
	}, map[uint]uint64{8: d(-1), 9: d(4)})
	if c.FFlags != flagNV {
		t.Errorf("sqrt flags = %#x, want NV only", c.FFlags)
	}
	if got := math.Float64frombits(c.FRegs[11]); got != 2 {
		t.Errorf("sqrt(4) = %v, want 2", got)
	}
}

func TestFPFlagsInexactOverflowUnderflow(t *testing.T) {
	// 1/3 is inexact, nothing else.
	c := runFP(t, []uint32{opFP(10, 7, 8, 9, 0x0d)},
		map[uint]uint64{8: d(1), 9: d(3)})
	if c.FFlags != flagNX {
		t.Errorf("1/3 flags = %#x, want NX only", c.FFlags)
	}
	// 1e308 * 10 overflows: RNE delivers +Inf with OF|NX; RTZ
	// delivers the largest finite double with OF|NX.
	c = runFP(t, []uint32{opFP(10, 7, 8, 9, 0x09)},
		map[uint]uint64{8: d(1e308), 9: d(10)})
	if !math.IsInf(math.Float64frombits(c.FRegs[10]), 1) || c.FFlags != flagOF|flagNX {
		t.Errorf("overflow RNE = %v flags %#x, want +Inf OF|NX", math.Float64frombits(c.FRegs[10]), c.FFlags)
	}
	c = runFP(t, []uint32{opFP(10, 1, 8, 9, 0x09)}, // rm=RTZ
		map[uint]uint64{8: d(1e308), 9: d(10)})
	if got := math.Float64frombits(c.FRegs[10]); got != math.MaxFloat64 || c.FFlags != flagOF|flagNX {
		t.Errorf("overflow RTZ = %v flags %#x, want MaxFloat64 OF|NX", got, c.FFlags)
	}
	// Half the smallest subnormal is a tie that rounds to zero:
	// underflow and inexact.
	minSub := math.Float64frombits(1)
	c = runFP(t, []uint32{opFP(10, 7, 8, 9, 0x09)},
		map[uint]uint64{8: d(minSub), 9: d(0.5)})
	if got := math.Float64frombits(c.FRegs[10]); got != 0 || c.FFlags != flagUF|flagNX {
		t.Errorf("underflow = %v flags %#x, want 0 UF|NX", got, c.FFlags)
	}
	// An exact result raises nothing.
	c = runFP(t, []uint32{opFP(10, 7, 8, 9, 0x01)},
		map[uint]uint64{8: d(1.5), 9: d(2.25)})
	if c.FFlags != 0 {
		t.Errorf("exact add flags = %#x, want 0", c.FFlags)
	}
}

func TestFPDirectedAndAwayRounding(t *testing.T) {
	// 1 + 2^-53 is exactly halfway between 1 and its successor:
	// RNE keeps 1, RMM steps up, RUP steps up, RTZ/RDN keep 1.
	half := math.Float64frombits(0x3ca0000000000000) // 2^-53
	next := math.Float64frombits(0x3ff0000000000001)
	for rm, want := range map[uint32]float64{
		rmRNE: 1, rmRMM: next, rmRUP: next, rmRTZ: 1, rmRDN: 1,
	} {
		c := runFP(t, []uint32{opFP(10, rm, 8, 9, 0x01)},
			map[uint]uint64{8: d(1), 9: d(half)})
		if got := math.Float64frombits(c.FRegs[10]); got != want {
			t.Errorf("rm=%d: 1+2^-53 = %v, want %v", rm, got, want)
		}
		if c.FFlags != flagNX {
			t.Errorf("rm=%d: flags = %#x, want NX", rm, c.FFlags)
		}
	}
	// Negative: -1 - 2^-53 under RDN steps away from zero; under
	// RUP it truncates back to -1.
	c := runFP(t, []uint32{opFP(10, rmRDN, 8, 9, 0x05)},
		map[uint]uint64{8: d(-1), 9: d(half)})
	if got := math.Float64frombits(c.FRegs[10]); got != -next {
		t.Errorf("RDN -1-2^-53 = %v, want %v", got, -next)
	}
	c = runFP(t, []uint32{opFP(10, rmRUP, 8, 9, 0x05)},
		map[uint]uint64{8: d(-1), 9: d(half)})
	if got := math.Float64frombits(c.FRegs[10]); got != -1 {
		t.Errorf("RUP -1-2^-53 = %v, want -1", got)
	}
}

func TestFPDynamicRoundingArithmetic(t *testing.T) {
	// frm=RUP, fadd.d with rm=DYN: 1 + 1e-20 (far below half an
	// ulp) steps one ulp up.
	c := New(0)
	c.FRM = rmRUP
	c.FRegs[8], c.FRegs[9] = d(1), d(1e-20)
	stepOne(t, c, opFP(10, 7, 8, 9, 0x01))
	if got := math.Float64frombits(c.FRegs[10]); got != math.Float64frombits(0x3ff0000000000001) {
		t.Errorf("dyn RUP 1+1e-20 = %v, want one ulp up", got)
	}
	// A reserved frm under DYN is an illegal instruction, and so
	// is a reserved static rm.
	c = New(0)
	c.FRM = 5
	c.FRegs[8], c.FRegs[9] = d(1), d(2)
	if err := stepErr(c, opFP(10, 7, 8, 9, 0x01)); err == nil {
		t.Error("fadd.d dyn with frm=5: want illegal instruction, got nil")
	}
	c = New(0)
	c.FRegs[8], c.FRegs[9] = d(1), d(2)
	if err := stepErr(c, opFP(10, 5, 8, 9, 0x01)); err == nil {
		t.Error("fadd.d rm=5: want illegal instruction, got nil")
	}
}

func TestFPSNaNAndComparisons(t *testing.T) {
	sNaN := uint64(0x7ff0000000000001)
	qNaN := uint64(0x7ff8000000000000)
	// Arithmetic on an sNaN raises NV and canonicalises; a qNaN
	// propagates quietly.
	c := runFP(t, []uint32{opFP(10, 7, 8, 9, 0x01)},
		map[uint]uint64{8: sNaN, 9: d(1)})
	if c.FFlags != flagNV || c.FRegs[10] != canonNaNF64 {
		t.Errorf("sNaN add: flags %#x result %#x, want NV + canonical", c.FFlags, c.FRegs[10])
	}
	c = runFP(t, []uint32{opFP(10, 7, 8, 9, 0x01)},
		map[uint]uint64{8: qNaN, 9: d(1)})
	if c.FFlags != 0 || c.FRegs[10] != canonNaNF64 {
		t.Errorf("qNaN add: flags %#x result %#x, want 0 + canonical", c.FFlags, c.FRegs[10])
	}
	// FEQ is quiet for a qNaN but signals an sNaN; FLT signals both.
	c = runFP(t, []uint32{opFP(10, 2, 8, 9, 0x51)}, // feq.d
		map[uint]uint64{8: qNaN, 9: d(1)})
	if c.FFlags != 0 {
		t.Errorf("feq qNaN flags = %#x, want 0", c.FFlags)
	}
	c = runFP(t, []uint32{opFP(10, 2, 8, 9, 0x51)},
		map[uint]uint64{8: sNaN, 9: d(1)})
	if c.FFlags != flagNV {
		t.Errorf("feq sNaN flags = %#x, want NV", c.FFlags)
	}
	c = runFP(t, []uint32{opFP(10, 1, 8, 9, 0x51)}, // flt.d
		map[uint]uint64{8: qNaN, 9: d(1)})
	if c.FFlags != flagNV {
		t.Errorf("flt qNaN flags = %#x, want NV", c.FFlags)
	}
	// FMIN with an sNaN raises NV and still returns the other operand.
	c = runFP(t, []uint32{opFP(10, 0, 8, 9, 0x15)}, // fmin.d
		map[uint]uint64{8: sNaN, 9: d(3)})
	if c.FFlags != flagNV || math.Float64frombits(c.FRegs[10]) != 3 {
		t.Errorf("fmin sNaN: flags %#x result %v, want NV + 3", c.FFlags, math.Float64frombits(c.FRegs[10]))
	}
}

func TestFPConvertFlags(t *testing.T) {
	// fcvt.w.d of 35.9 (RNE) is inexact; of 1e300 invalid; of an
	// exact integer, neither.
	c := runFP(t, []uint32{opFP(10, 0, 8, 0, 0x61)}, map[uint]uint64{8: d(35.9)})
	if c.FFlags != flagNX || c.Reg(10) != 36 {
		t.Errorf("fcvt 35.9: flags %#x result %d, want NX + 36", c.FFlags, c.Reg(10))
	}
	c = runFP(t, []uint32{opFP(10, 0, 8, 0, 0x61)}, map[uint]uint64{8: d(1e300)})
	if c.FFlags != flagNV {
		t.Errorf("fcvt 1e300: flags %#x, want NV", c.FFlags)
	}
	c = runFP(t, []uint32{opFP(10, 0, 8, 0, 0x61)}, map[uint]uint64{8: d(35)})
	if c.FFlags != 0 {
		t.Errorf("fcvt 35: flags %#x, want 0", c.FFlags)
	}
	// fcvt.d.l of 2^53+1 is inexact (rounds to 2^53).
	c = New(0)
	c.Regs[8] = (1 << 53) + 1
	stepOne(t, c, opFP(10, 0, 8, 2, 0x69)) // fcvt.d.l f10, a0 (rs2 field selects L)
	if got := math.Float64frombits(c.FRegs[10]); got != 1<<53 || c.FFlags != flagNX {
		t.Errorf("fcvt.d.l 2^53+1: result %v flags %#x, want 2^53 NX", got, c.FFlags)
	}
	// fcvt.s.d of 1e300 overflows to +Inf with OF|NX.
	c = runFP(t, []uint32{opFP(10, 7, 8, 1, 0x20)}, // rs2 field names the source format (D=1)
		map[uint]uint64{8: d(1e300)})
	if got := math.Float32frombits(uint32(c.FRegs[10])); !math.IsInf(float64(got), 1) || c.FFlags != flagOF|flagNX {
		t.Errorf("fcvt.s.d 1e300: result %v flags %#x, want +Inf OF|NX", got, c.FFlags)
	}
}

func TestFPSqrtDirectedRounding(t *testing.T) {
	rne := math.Sqrt2
	c := runFP(t, []uint32{opFP(10, rmRTZ, 8, 0, 0x2d)}, map[uint]uint64{8: d(2)})
	lo := math.Float64frombits(c.FRegs[10])
	c = runFP(t, []uint32{opFP(10, rmRUP, 8, 0, 0x2d)}, map[uint]uint64{8: d(2)})
	hi := math.Float64frombits(c.FRegs[10])
	// The RNE result (math.Sqrt2) is the upper neighbour here: the
	// true root sits between lo and hi, one ulp apart.
	if !(lo < rne && hi == rne) || math.Float64bits(hi)-math.Float64bits(lo) != 1 {
		t.Errorf("sqrt(2) RTZ=%v RUP=%v, want neighbours straddling %v", lo, hi, rne)
	}
	if c.FFlags != flagNX {
		t.Errorf("sqrt(2) flags = %#x, want NX", c.FFlags)
	}
}
