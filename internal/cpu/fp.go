package cpu

// RV64F/RV64D floating-point arithmetic (opcode OP-FP and the four
// fused multiply-add opcodes), on top of the FP load/store support in
// cpu.go.
//
// Reference: The RISC-V Instruction Set Manual, Volume I: the F and D
// extension chapters — instruction encodings by funct7, NaN-boxing of
// single-precision values in 64-bit registers, canonical NaN results,
// and the conversion rules (rounding modes, saturation on overflow,
// NaN converting to the largest destination value).
//
// The rounding-mode field (rm) is honoured for conversions, with
// rm=DYN reading the frm CSR. Arithmetic always runs as
// round-to-nearest-even, and the accrued exception flags in fflags
// are not set by execution (guests can still write them via CSR
// instructions, which is all musl's fenv needs to run).

import (
	"errors"
	"math"
	"math/big"
)

// Canonical NaN bit patterns, returned by every FP operation whose
// result is a NaN.
const (
	canonNaNF32 = 0x7fc00000
	canonNaNF64 = 0x7ff8000000000000
)

// Rounding modes from the rm field. rmDyn reads the frm CSR, whose
// reset value is RNE.
const (
	rmRNE = 0 // nearest, ties to even
	rmRTZ = 1 // toward zero
	rmRDN = 2 // toward -inf
	rmRUP = 3 // toward +inf
	rmRMM = 4 // nearest, ties to maximum magnitude (away from zero)
	rmDyn = 7 // dynamic: use frm (RNE here)
)

var errBadRM = errors.New("reserved rounding mode")

// f32 reads an FP register as a single-precision operand: a value
// that is not properly NaN-boxed (upper 32 bits not all ones) is the
// canonical single-precision NaN, per the spec.
func f32(reg uint64) float32 {
	if uint32(reg>>32) != 0xffffffff {
		return math.Float32frombits(canonNaNF32)
	}
	return math.Float32frombits(uint32(reg))
}

// f64 reads an FP register as a double-precision operand.
func f64(reg uint64) float64 { return math.Float64frombits(reg) }

// box32 stores a single-precision result, NaN-boxed.
func box32(f float32) uint64 {
	return 0xffffffff00000000 | uint64(math.Float32bits(f))
}

// canon32/canon64 replace a NaN result with the canonical NaN, as
// the spec requires of arithmetic operations.
func canon32(f float32) float32 {
	if math.IsNaN(float64(f)) {
		return math.Float32frombits(canonNaNF32)
	}
	return f
}

func canon64(f float64) float64 {
	if math.IsNaN(f) {
		return math.Float64frombits(canonNaNF64)
	}
	return f
}

// stepFP executes one OP-FP instruction (opcode 0x53). rd, rs1, rs2,
// funct3 (the rounding mode for most operations) and funct7 come from
// the decoder in cpu.go.
func (c *CPU) stepFP(insn uint32, rd uint, funct3 uint32, rs1, rs2 uint, funct7 uint32) error {
	// The dynamic rounding mode reads frm; a reserved frm value
	// surfaces as an illegal instruction from the conversion
	// helpers, which reject modes 5 and 6.
	rm := funct3
	if rm == rmDyn {
		rm = c.FRM
	}
	single := funct7&1 == 0 // in most funct7 groups, even is S and odd is D
	switch funct7 {
	case 0x00, 0x01: // FADD
		if single {
			c.FRegs[rd] = box32(canon32(f32(c.FRegs[rs1]) + f32(c.FRegs[rs2])))
		} else {
			c.FRegs[rd] = math.Float64bits(canon64(f64(c.FRegs[rs1]) + f64(c.FRegs[rs2])))
		}
	case 0x04, 0x05: // FSUB
		if single {
			c.FRegs[rd] = box32(canon32(f32(c.FRegs[rs1]) - f32(c.FRegs[rs2])))
		} else {
			c.FRegs[rd] = math.Float64bits(canon64(f64(c.FRegs[rs1]) - f64(c.FRegs[rs2])))
		}
	case 0x08, 0x09: // FMUL
		if single {
			c.FRegs[rd] = box32(canon32(f32(c.FRegs[rs1]) * f32(c.FRegs[rs2])))
		} else {
			c.FRegs[rd] = math.Float64bits(canon64(f64(c.FRegs[rs1]) * f64(c.FRegs[rs2])))
		}
	case 0x0c, 0x0d: // FDIV (Go's IEEE division gives the spec's Inf/NaN cases)
		if single {
			c.FRegs[rd] = box32(canon32(f32(c.FRegs[rs1]) / f32(c.FRegs[rs2])))
		} else {
			c.FRegs[rd] = math.Float64bits(canon64(f64(c.FRegs[rs1]) / f64(c.FRegs[rs2])))
		}
	case 0x2c, 0x2d: // FSQRT
		if rs2 != 0 {
			return illegal(c.PC, insn)
		}
		if single {
			c.FRegs[rd] = box32(canon32(float32(math.Sqrt(float64(f32(c.FRegs[rs1]))))))
		} else {
			c.FRegs[rd] = math.Float64bits(canon64(math.Sqrt(f64(c.FRegs[rs1]))))
		}
	case 0x10, 0x11: // FSGNJ / FSGNJN / FSGNJX: bit operations, no canonicalisation
		switch funct3 {
		case 0, 1, 2:
		default:
			return illegal(c.PC, insn)
		}
		if single {
			a := math.Float32bits(f32(c.FRegs[rs1]))
			b := math.Float32bits(f32(c.FRegs[rs2]))
			c.FRegs[rd] = box32(math.Float32frombits(sgnj32(a, b, funct3)))
		} else {
			c.FRegs[rd] = sgnj64(c.FRegs[rs1], c.FRegs[rs2], funct3)
		}
	case 0x14, 0x15: // FMIN (funct3=0) / FMAX (funct3=1)
		if funct3 > 1 {
			return illegal(c.PC, insn)
		}
		if single {
			r := minMax64(float64(f32(c.FRegs[rs1])), float64(f32(c.FRegs[rs2])), funct3 == 1)
			c.FRegs[rd] = box32(float32(r))
		} else {
			r := minMax64(f64(c.FRegs[rs1]), f64(c.FRegs[rs2]), funct3 == 1)
			c.FRegs[rd] = math.Float64bits(r)
		}
	case 0x20: // FCVT.S.D
		if rs2 != 1 {
			return illegal(c.PC, insn)
		}
		r, err := roundF64toF32(f64(c.FRegs[rs1]), rm)
		if err != nil {
			return illegal(c.PC, insn)
		}
		c.FRegs[rd] = box32(r)
	case 0x21: // FCVT.D.S (widening is exact; a NaN becomes canonical)
		if rs2 != 0 {
			return illegal(c.PC, insn)
		}
		c.FRegs[rd] = math.Float64bits(canon64(float64(f32(c.FRegs[rs1]))))
	case 0x50, 0x51: // FEQ (funct3=2) / FLT (1) / FLE (0), result to an integer register
		if funct3 > 2 {
			return illegal(c.PC, insn)
		}
		if single {
			c.SetReg(rd, boolU64(fpCmp(float64(f32(c.FRegs[rs1])), float64(f32(c.FRegs[rs2])), funct3)))
		} else {
			c.SetReg(rd, boolU64(fpCmp(f64(c.FRegs[rs1]), f64(c.FRegs[rs2]), funct3)))
		}
	case 0x60, 0x61: // FCVT to integer: rs2 selects W/WU/L/LU
		var v float64
		if single {
			v = float64(f32(c.FRegs[rs1]))
		} else {
			v = f64(c.FRegs[rs1])
		}
		r, err := fcvtToInt(v, uint32(rs2), rm)
		if err != nil {
			return illegal(c.PC, insn)
		}
		c.SetReg(rd, r)
	case 0x68, 0x69: // FCVT from integer: rs2 selects W/WU/L/LU
		if rs2 > 3 {
			return illegal(c.PC, insn)
		}
		if single {
			r, err := fcvtFromInt32(c.Reg(rs1), uint32(rs2), rm)
			if err != nil {
				return illegal(c.PC, insn)
			}
			c.FRegs[rd] = box32(r)
		} else {
			r, err := fcvtFromInt64(c.Reg(rs1), uint32(rs2), rm)
			if err != nil {
				return illegal(c.PC, insn)
			}
			c.FRegs[rd] = math.Float64bits(r)
		}
	case 0x70, 0x71: // FMV.X (funct3=0) / FCLASS (funct3=1)
		if rs2 != 0 {
			return illegal(c.PC, insn)
		}
		switch funct3 {
		case 0: // FMV.X.W sign-extends the low 32 bits; FMV.X.D copies all 64
			if single {
				c.SetReg(rd, uint64(int64(int32(c.FRegs[rs1]))))
			} else {
				c.SetReg(rd, c.FRegs[rs1])
			}
		case 1:
			if single {
				c.SetReg(rd, fclass32(f32(c.FRegs[rs1])))
			} else {
				c.SetReg(rd, fclass64(f64(c.FRegs[rs1])))
			}
		default:
			return illegal(c.PC, insn)
		}
	case 0x78, 0x79: // FMV.W.X / FMV.D.X
		if funct3 != 0 || rs2 != 0 {
			return illegal(c.PC, insn)
		}
		if single {
			c.FRegs[rd] = box32(math.Float32frombits(uint32(c.Reg(rs1))))
		} else {
			c.FRegs[rd] = c.Reg(rs1)
		}
	default:
		return illegal(c.PC, insn)
	}
	return nil
}

// stepFMA executes the R4-format fused multiply-add opcodes: 0x43
// FMADD, 0x47 FMSUB, 0x4b FNMSUB, 0x4f FNMADD. rs3 is insn[31:27] and
// the format (00=S, 01=D) is insn[26:25].
func (c *CPU) stepFMA(insn uint32) error {
	opcode := insn & 0x7f
	rd := uint((insn >> 7) & 0x1f)
	rs1 := uint((insn >> 15) & 0x1f)
	rs2 := uint((insn >> 20) & 0x1f)
	rs3 := uint((insn >> 27) & 0x1f)
	// FMADD +ab+c, FMSUB +ab-c, FNMSUB -ab+c, FNMADD -ab-c.
	negProd := opcode == 0x4b || opcode == 0x4f
	negAdd := opcode == 0x47 || opcode == 0x4f
	switch (insn >> 25) & 0x3 {
	case 0: // S: through float64 FMA (a float32 product is exact in float64)
		a, b, d := float64(f32(c.FRegs[rs1])), float64(f32(c.FRegs[rs2])), float64(f32(c.FRegs[rs3]))
		if negProd {
			a = -a
		}
		if negAdd {
			d = -d
		}
		c.FRegs[rd] = box32(canon32(float32(math.FMA(a, b, d))))
	case 1: // D
		a, b, d := f64(c.FRegs[rs1]), f64(c.FRegs[rs2]), f64(c.FRegs[rs3])
		if negProd {
			a = -a
		}
		if negAdd {
			d = -d
		}
		c.FRegs[rd] = math.Float64bits(canon64(math.FMA(a, b, d)))
	default:
		return illegal(c.PC, insn)
	}
	return nil
}

// CSR numbers for the floating-point control and status registers.
const (
	csrFFlags = 0x001
	csrFRM    = 0x002
	csrFCSR   = 0x003
)

// stepCSR executes one CSR instruction (SYSTEM with funct3 != 0).
// Only the FP CSRs exist; any other CSR number is an illegal
// instruction. The semantics follow the spec: CSRRW always writes,
// CSRRS/CSRRC write only when their source is not x0 (or, for the
// immediate forms, when the immediate is not zero), and rd receives
// the old value.
func (c *CPU) stepCSR(insn uint32, rd uint, funct3 uint32, rs1 uint) error {
	csr := insn >> 20
	var old uint64
	switch csr {
	case csrFFlags:
		old = uint64(c.FFlags & 0x1f)
	case csrFRM:
		old = uint64(c.FRM & 0x7)
	case csrFCSR:
		old = uint64((c.FRM&0x7)<<5 | (c.FFlags & 0x1f))
	default:
		return illegal(c.PC, insn)
	}
	write := func(v uint64) {
		switch csr {
		case csrFFlags:
			c.FFlags = uint32(v) & 0x1f
		case csrFRM:
			c.FRM = uint32(v) & 0x7
		case csrFCSR:
			c.FFlags = uint32(v) & 0x1f
			c.FRM = uint32(v>>5) & 0x7
		}
	}
	src := c.Reg(rs1)
	if funct3 >= 5 { // immediate forms: the rs1 field is a 5-bit immediate
		src = uint64(rs1)
	}
	switch funct3 {
	case 1, 5: // CSRRW / CSRRWI
		write(src)
	case 2, 6: // CSRRS / CSRRSI
		if rs1 != 0 {
			write(old | src)
		}
	case 3, 7: // CSRRC / CSRRCI
		if rs1 != 0 {
			write(old &^ src)
		}
	default:
		return illegal(c.PC, insn)
	}
	c.SetReg(rd, old)
	return nil
}

func boolU64(b bool) uint64 {
	if b {
		return 1
	}
	return 0
}

// sgnj32/sgnj64 implement FSGNJ (funct3=0), FSGNJN (1) and FSGNJX (2):
// the result takes its magnitude from a and its sign from b, negated,
// or XORed, respectively.
func sgnj32(a, b uint32, funct3 uint32) uint32 {
	switch funct3 {
	case 0:
		return a&^0x80000000 | b&0x80000000
	case 1:
		return a&^0x80000000 | ^b&0x80000000
	default: // 2
		return a ^ b&0x80000000
	}
}

func sgnj64(a, b uint64, funct3 uint32) uint64 {
	const sign = 1 << 63
	switch funct3 {
	case 0:
		return a&^sign | b&sign
	case 1:
		return a&^sign | ^b&sign
	default: // 2
		return a ^ b&sign
	}
}

// fpCmp evaluates FEQ/FLT/FLE (funct3 2/1/0). Go's comparisons already
// return false whenever an operand is NaN, as the spec requires.
func fpCmp(a, b float64, funct3 uint32) bool {
	switch funct3 {
	case 0:
		return a <= b
	case 1:
		return a < b
	default: // 2
		return a == b
	}
}

// minMax64 implements FMIN (isMax=false) and FMAX: a NaN operand
// yields the other operand, two NaNs yield the canonical NaN, and
// -0 sorts below +0.
func minMax64(a, b float64, isMax bool) float64 {
	if math.IsNaN(a) || math.IsNaN(b) {
		switch {
		case math.IsNaN(a) && math.IsNaN(b):
			return math.Float64frombits(canonNaNF64)
		case math.IsNaN(a):
			return b
		default:
			return a
		}
	}
	if a == 0 && b == 0 && math.Signbit(a) != math.Signbit(b) {
		if isMax {
			return math.Copysign(0, 1)
		}
		return math.Copysign(0, -1)
	}
	if isMax {
		return math.Max(a, b)
	}
	return math.Min(a, b)
}

// roundToInt rounds v to an integral float64 under rm, as FCVT to an
// integer does before clamping.
func roundToInt(v float64, rm uint32) (float64, error) {
	switch rm {
	case rmRNE, rmDyn:
		return math.RoundToEven(v), nil
	case rmRTZ:
		return math.Trunc(v), nil
	case rmRDN:
		return math.Floor(v), nil
	case rmRUP:
		return math.Ceil(v), nil
	case rmRMM:
		return math.Round(v), nil
	}
	return 0, errBadRM
}

// fcvtToInt converts v to the integer destination rs2 selects (0=W,
// 1=WU, 2=L, 3=LU), rounding per rm and saturating on overflow; a NaN
// converts to the largest destination value. W/WU results are
// sign-extended to 64 bits.
func fcvtToInt(v float64, rs2, rm uint32) (uint64, error) {
	r, err := roundToInt(v, rm)
	if err != nil {
		return 0, err
	}
	switch rs2 {
	case 0: // W
		if math.IsNaN(v) || r > math.MaxInt32 {
			return uint64(int64(math.MaxInt32)), nil
		}
		if r < math.MinInt32 {
			return 0xffffffff80000000, nil // MinInt32, sign-extended
		}
		return uint64(int64(int32(r))), nil
	case 1: // WU
		if math.IsNaN(v) || r > math.MaxUint32 {
			return 0xffffffffffffffff, nil // MaxUint32, sign-extended
		}
		if r < 0 {
			return 0, nil
		}
		return uint64(int64(int32(uint32(r)))), nil
	case 2: // L
		if math.IsNaN(v) || r >= 9223372036854775808.0 { // 2^63
			return math.MaxInt64, nil
		}
		if r < -9223372036854775808.0 {
			return 0x8000000000000000, nil // MinInt64
		}
		return uint64(int64(r)), nil
	case 3: // LU
		if math.IsNaN(v) || r >= 18446744073709551616.0 { // 2^64
			return math.MaxUint64, nil
		}
		if r < 0 {
			return 0, nil
		}
		return uint64(r), nil
	}
	return 0, errBadRM
}

// fcvtFromInt converts the integer in reg (read per the rs2 selector:
// 0=W signed, 1=WU, 2=L signed, 3=LU) to a big.Float under rm. The
// 128-bit precision keeps the value exact, so the final Float32 /
// Float64 rounding is the only one.
func fcvtFromInt(reg uint64, rs2, rm uint32) (*big.Float, error) {
	var mode big.RoundingMode
	switch rm {
	case rmRNE, rmDyn:
		mode = big.ToNearestEven
	case rmRTZ:
		mode = big.ToZero
	case rmRDN:
		mode = big.ToNegativeInf
	case rmRUP:
		mode = big.ToPositiveInf
	case rmRMM:
		mode = big.ToNearestAway
	default:
		return nil, errBadRM
	}
	f := new(big.Float).SetPrec(128).SetMode(mode)
	switch rs2 {
	case 0:
		f.SetInt64(int64(int32(reg)))
	case 1:
		f.SetUint64(uint64(uint32(reg)))
	case 2:
		f.SetInt64(int64(reg))
	case 3:
		f.SetUint64(reg)
	}
	return f, nil
}

func fcvtFromInt32(reg uint64, rs2, rm uint32) (float32, error) {
	f, err := fcvtFromInt(reg, rs2, rm)
	if err != nil {
		return 0, err
	}
	r, _ := f.Float32()
	return r, nil
}

func fcvtFromInt64(reg uint64, rs2, rm uint32) (float64, error) {
	f, err := fcvtFromInt(reg, rs2, rm)
	if err != nil {
		return 0, err
	}
	r, _ := f.Float64()
	return r, nil
}

// roundF64toF32 converts a double to a single under rm (FCVT.S.D).
// Go's conversion rounds to nearest-even; the directed modes adjust
// by one ulp when the conversion was inexact, and RMM differs from
// RNE only on exact ties.
func roundF64toF32(v float64, rm uint32) (float32, error) {
	if math.IsNaN(v) {
		return math.Float32frombits(canonNaNF32), nil
	}
	f := float32(v)
	if math.IsInf(float64(f), 0) || float64(f) == v {
		return f, nil // overflow keeps the RNE infinity; exact values are mode-independent
	}
	switch rm {
	case rmRNE, rmDyn:
		return f, nil
	case rmRTZ:
		if math.Abs(float64(f)) > math.Abs(v) {
			return towardZero32(f), nil
		}
		return f, nil
	case rmRDN:
		if float64(f) > v {
			return nextDown32(f), nil
		}
		return f, nil
	case rmRUP:
		if float64(f) < v {
			return nextUp32(f), nil
		}
		return f, nil
	case rmRMM:
		var other float32
		if float64(f) < v {
			other = nextUp32(f)
		} else {
			other = nextDown32(f)
		}
		if v-float64(f) == float64(other)-v && math.Abs(float64(other)) > math.Abs(float64(f)) {
			return other, nil // exact tie: take the larger magnitude
		}
		return f, nil
	}
	return 0, errBadRM
}

// nextUp32/nextDown32/towardZero32 step one ulp in the named
// direction. They are only called on finite, nonzero-magnitude
// results of an inexact conversion.
func nextUp32(f float32) float32 {
	b := math.Float32bits(f)
	if f > 0 {
		return math.Float32frombits(b + 1)
	}
	return math.Float32frombits(b - 1)
}

func nextDown32(f float32) float32 {
	b := math.Float32bits(f)
	if f > 0 {
		return math.Float32frombits(b - 1)
	}
	return math.Float32frombits(b + 1)
}

func towardZero32(f float32) float32 {
	b := math.Float32bits(f)
	if f > 0 {
		return math.Float32frombits(b - 1)
	}
	return math.Float32frombits(b + 1)
}

// fclass32/fclass64 return the FCLASS bitmask: bit 0 -Inf, 1 -normal,
// 2 -subnormal, 3 -0, 4 +0, 5 +subnormal, 6 +normal, 7 +Inf,
// 8 signaling NaN, 9 quiet NaN.
func fclass64(v float64) uint64 {
	b := math.Float64bits(v)
	return fclass(b>>63 != 0, b>>52&0x7ff, 0x7ff, b&0xfffffffffffff, b>>51&1 != 0)
}

func fclass32(v float32) uint64 {
	b := math.Float32bits(v)
	return fclass(b>>31 != 0, uint64(b>>23&0xff), 0xff, uint64(b&0x7fffff), b>>22&1 != 0)
}

func fclass(neg bool, exp, maxExp, mant uint64, quiet bool) uint64 {
	bit := func(i uint) uint64 { return 1 << i }
	switch {
	case exp == maxExp && mant != 0: // NaN
		if quiet {
			return bit(9)
		}
		return bit(8)
	case exp == maxExp: // Inf
		if neg {
			return bit(0)
		}
		return bit(7)
	case exp == 0 && mant == 0: // zero
		if neg {
			return bit(3)
		}
		return bit(4)
	case exp == 0: // subnormal
		if neg {
			return bit(2)
		}
		return bit(5)
	default: // normal
		if neg {
			return bit(1)
		}
		return bit(6)
	}
}
