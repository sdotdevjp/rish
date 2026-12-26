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
// The rounding-mode field (rm) is honoured by arithmetic and by
// conversions alike, with rm=DYN reading the frm CSR; a reserved
// mode (5, 6, or a frm of 7 under DYN) is an illegal instruction.
// Execution accrues the exception flags in fflags — NV, DZ, OF, UF
// and NX as the spec defines them — through the exact rounding
// engine in fp_exec.go. musl's fenv therefore observes real flags:
// a guest can clear fflags, run 1.0/0.0, and read DZ back.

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
	rmDyn = 7 // dynamic: use frm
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

// operandS reads a single-precision operand and whether it is a
// signaling NaN. An improperly boxed register reads as the canonical
// (quiet) NaN, never a signaling one.
func (c *CPU) operandS(rs uint) (float32, bool) {
	reg := c.FRegs[rs]
	boxed := uint32(reg>>32) == 0xffffffff
	return f32(reg), boxed && isSNaN32(uint32(reg))
}

// operandD reads a double-precision operand and whether it is a
// signaling NaN.
func (c *CPU) operandD(rs uint) (float64, bool) {
	reg := c.FRegs[rs]
	return f64(reg), isSNaN64(reg)
}

// storeArith delivers a binary-arithmetic result to rd, raising its
// flags and canonicalising a NaN result.
func (c *CPU) storeArith(rd uint, single bool, res arithResult) {
	c.raise(res.flags)
	if single {
		if res.nan {
			c.FRegs[rd] = box32(math.Float32frombits(canonNaNF32))
			return
		}
		c.FRegs[rd] = box32(float32(res.v))
		return
	}
	if res.nan {
		c.FRegs[rd] = canonNaNF64
		return
	}
	c.FRegs[rd] = math.Float64bits(res.v)
}

// stepFP executes one OP-FP instruction (opcode 0x53). rd, rs1, rs2,
// funct3 (the rounding mode for most operations) and funct7 come from
// the decoder in cpu.go.
func (c *CPU) stepFP(insn uint32, rd uint, funct3 uint32, rs1, rs2 uint, funct7 uint32) error {
	// The dynamic rounding mode reads frm; a reserved value surfaces
	// as an illegal instruction from the operations that use rm.
	rm := funct3
	if rm == rmDyn {
		rm = c.FRM
	}
	single := funct7&1 == 0 // in most funct7 groups, even is S and odd is D
	bin := func(op byte) error {
		if !validRM(rm) {
			return illegal(c.PC, insn)
		}
		if single {
			a, aS := c.operandS(rs1)
			b, bS := c.operandS(rs2)
			c.storeArith(rd, true, binaryArith(op, true, float64(a), float64(b), aS, bS, rm))
		} else {
			a, aS := c.operandD(rs1)
			b, bS := c.operandD(rs2)
			c.storeArith(rd, false, binaryArith(op, false, a, b, aS, bS, rm))
		}
		return nil
	}
	switch funct7 {
	case 0x00, 0x01: // FADD
		return bin('+')
	case 0x04, 0x05: // FSUB
		return bin('-')
	case 0x08, 0x09: // FMUL
		return bin('*')
	case 0x0c, 0x0d: // FDIV
		return bin('/')
	case 0x2c, 0x2d: // FSQRT
		if rs2 != 0 {
			return illegal(c.PC, insn)
		}
		if !validRM(rm) {
			return illegal(c.PC, insn)
		}
		var a float64
		var aS bool
		if single {
			f, s := c.operandS(rs1)
			a, aS = float64(f), s
		} else {
			a, aS = c.operandD(rs1)
		}
		res := arithResult{}
		switch {
		case aS:
			res = arithResult{nan: true, flags: flagNV}
		case math.IsNaN(a):
			res = arithResult{nan: true}
		case a < 0: // includes -Inf; -0 is not < 0 and keeps its sign below
			res = arithResult{nan: true, flags: flagNV}
		case a == 0 || math.IsInf(a, 0):
			res = arithResult{v: a}
		default:
			cand := math.Sqrt(a)
			if single {
				cand = float64(float32(cand))
			}
			v, flags := sqrtRound(ratOf(a), cand, rm, single)
			res = arithResult{v: v, flags: flags}
		}
		c.storeArith(rd, single, res)
	case 0x10, 0x11: // FSGNJ / FSGNJN / FSGNJX: bit operations, no canonicalisation, no flags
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
			a, aS := c.operandS(rs1)
			b, bS := c.operandS(rs2)
			if aS || bS {
				c.raise(flagNV)
			}
			r := minMax64(float64(a), float64(b), funct3 == 1)
			c.FRegs[rd] = box32(float32(r))
		} else {
			a, aS := c.operandD(rs1)
			b, bS := c.operandD(rs2)
			if aS || bS {
				c.raise(flagNV)
			}
			r := minMax64(a, b, funct3 == 1)
			c.FRegs[rd] = math.Float64bits(r)
		}
	case 0x20: // FCVT.S.D
		if rs2 != 1 {
			return illegal(c.PC, insn)
		}
		if !validRM(rm) {
			return illegal(c.PC, insn)
		}
		v, vS := c.operandD(rs1)
		switch {
		case vS:
			c.raise(flagNV)
			c.FRegs[rd] = box32(math.Float32frombits(canonNaNF32))
		case math.IsNaN(v):
			c.FRegs[rd] = box32(math.Float32frombits(canonNaNF32))
		case math.IsInf(v, 0):
			c.FRegs[rd] = box32(math.Float32frombits(float32InfBits(v)))
		case v == 0:
			c.FRegs[rd] = box32(math.Float32frombits(float32ZeroBits(v)))
		default:
			r, flags := roundRat(ratOf(v), rm, specS)
			c.raise(flags)
			c.FRegs[rd] = box32(float32(r))
		}
	case 0x21: // FCVT.D.S (widening is exact; a NaN becomes canonical)
		if rs2 != 0 {
			return illegal(c.PC, insn)
		}
		f, fS := c.operandS(rs1)
		if fS {
			c.raise(flagNV)
		}
		c.FRegs[rd] = math.Float64bits(canon64(float64(f)))
	case 0x50, 0x51: // FEQ (funct3=2) / FLT (1) / FLE (0), result to an integer register
		if funct3 > 2 {
			return illegal(c.PC, insn)
		}
		var a, b float64
		var aS, bS bool
		if single {
			fa, sa := c.operandS(rs1)
			fb, sb := c.operandS(rs2)
			a, b, aS, bS = float64(fa), float64(fb), sa, sb
		} else {
			a, aS = c.operandD(rs1)
			b, bS = c.operandD(rs2)
		}
		// FEQ is the quiet comparison: it signals NV only for a
		// signaling NaN. FLT/FLE are signaling: any NaN raises NV.
		if funct3 == 2 {
			if aS || bS {
				c.raise(flagNV)
			}
		} else if math.IsNaN(a) || math.IsNaN(b) {
			c.raise(flagNV)
		}
		c.SetReg(rd, boolU64(fpCmp(a, b, funct3)))
	case 0x60, 0x61: // FCVT to integer: rs2 selects W/WU/L/LU
		var v float64
		if single {
			f, _ := c.operandS(rs1)
			v = float64(f)
		} else {
			v, _ = c.operandD(rs1)
		}
		if !validRM(rm) {
			return illegal(c.PC, insn)
		}
		r, flags, err := fcvtToInt(v, uint32(rs2), rm)
		if err != nil {
			return illegal(c.PC, insn)
		}
		c.raise(flags)
		c.SetReg(rd, r)
	case 0x68, 0x69: // FCVT from integer: rs2 selects W/WU/L/LU
		if rs2 > 3 {
			return illegal(c.PC, insn)
		}
		if !validRM(rm) {
			return illegal(c.PC, insn)
		}
		exact := intRat(c.Reg(rs1), uint32(rs2))
		if single {
			r, flags := roundRat(exact, rm, specS)
			c.raise(flags)
			c.FRegs[rd] = box32(float32(r))
		} else {
			r, flags := roundRat(exact, rm, specD)
			c.raise(flags)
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

func float32InfBits(v float64) uint32 {
	if v < 0 {
		return 0xff800000
	}
	return 0x7f800000
}

func float32ZeroBits(v float64) uint32 {
	if math.Signbit(v) {
		return 0x80000000
	}
	return 0
}

// stepFMA executes the R4-format fused multiply-add opcodes: 0x43
// FMADD, 0x47 FMSUB, 0x4b FNMSUB, 0x4f FNMADD. rs3 is insn[31:27] and
// the format (00=S, 01=D) is insn[26:25]. The product is not rounded
// before the addition: the exact product-plus-addend is rounded
// once, as the fused operation requires.
func (c *CPU) stepFMA(insn uint32) error {
	opcode := insn & 0x7f
	rd := uint((insn >> 7) & 0x1f)
	rs1 := uint((insn >> 15) & 0x1f)
	rs2 := uint((insn >> 20) & 0x1f)
	rs3 := uint((insn >> 27) & 0x1f)
	rm := (insn >> 12) & 0x7
	if rm == rmDyn {
		rm = uint32(c.FRM)
	}
	if !validRM(rm) {
		return illegal(c.PC, insn)
	}
	// FMADD +ab+c, FMSUB +ab-c, FNMSUB -ab+c, FNMADD -ab-c.
	negProd := opcode == 0x4b || opcode == 0x4f
	negAdd := opcode == 0x47 || opcode == 0x4f
	var single bool
	var a, b, d float64
	var aS, bS, dS bool
	switch (insn >> 25) & 0x3 {
	case 0: // S
		single = true
		fa, sa := c.operandS(rs1)
		fb, sb := c.operandS(rs2)
		fd, sd := c.operandS(rs3)
		a, b, d, aS, bS, dS = float64(fa), float64(fb), float64(fd), sa, sb, sd
	case 1: // D
		a, aS = c.operandD(rs1)
		b, bS = c.operandD(rs2)
		d, dS = c.operandD(rs3)
	default:
		return illegal(c.PC, insn)
	}
	res := arithResult{}
	switch {
	case aS || bS || dS:
		res = arithResult{nan: true, flags: flagNV}
	case math.IsNaN(a) || math.IsNaN(b) || math.IsNaN(d):
		res = arithResult{nan: true}
	default:
		if negAdd {
			d = -d
		}
		prodSign := math.Signbit(a) != math.Signbit(b)
		if negProd {
			prodSign = !prodSign
		}
		prodInf := math.IsInf(a, 0) || math.IsInf(b, 0)
		prodZero := a == 0 || b == 0
		switch {
		case (math.IsInf(a, 0) && b == 0) || (math.IsInf(b, 0) && a == 0):
			res = arithResult{nan: true, flags: flagNV} // Inf * 0
		case prodInf && math.IsInf(d, 0) && prodSign != math.Signbit(d):
			res = arithResult{nan: true, flags: flagNV} // Inf + -Inf
		case prodInf:
			res = arithResult{v: signedInf(prodSign)}
		case math.IsInf(d, 0):
			res = arithResult{v: signedInf(math.Signbit(d))}
		case prodZero && d == 0:
			if prodSign == math.Signbit(d) {
				res = arithResult{v: signedZero(prodSign)}
			} else {
				res = arithResult{v: signedZero(rm == rmRDN)}
			}
		default:
			exact := new(big.Rat).Mul(ratOf(a), ratOf(b))
			if negProd {
				exact.Neg(exact)
			}
			exact.Add(exact, ratOf(d))
			if exact.Sign() == 0 {
				res = arithResult{v: signedZero(rm == rmRDN)}
			} else {
				v, flags := roundRat(exact, rm, specFor(single))
				res = arithResult{v: v, flags: flags}
			}
		}
	}
	c.storeArith(rd, single, res)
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
	case rmRNE:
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
// sign-extended to 64 bits. The flags follow the spec: NV for a NaN
// or an out-of-range result, NX when a finite in-range value loses
// its fractional part to the rounding.
func fcvtToInt(v float64, rs2, rm uint32) (uint64, uint32, error) {
	if rs2 > 3 {
		return 0, 0, errBadRM
	}
	if math.IsNaN(v) {
		switch rs2 {
		case 0, 2:
			if rs2 == 0 {
				return uint64(int64(math.MaxInt32)), flagNV, nil
			}
			return math.MaxInt64, flagNV, nil
		case 1:
			return 0xffffffffffffffff, flagNV, nil // MaxUint32, sign-extended
		default:
			return math.MaxUint64, flagNV, nil
		}
	}
	r, err := roundToInt(v, rm)
	if err != nil {
		return 0, 0, err
	}
	out := func() bool {
		switch rs2 {
		case 0:
			return r > math.MaxInt32 || r < math.MinInt32
		case 1:
			return r > math.MaxUint32 || r < 0
		case 2:
			return r >= 9223372036854775808.0 || r < -9223372036854775808.0
		default:
			return r >= 18446744073709551616.0 || r < 0
		}
	}()
	if out {
		switch rs2 {
		case 0:
			if r > math.MaxInt32 {
				return uint64(int64(math.MaxInt32)), flagNV, nil
			}
			return 0xffffffff80000000, flagNV, nil
		case 1:
			if r > math.MaxUint32 {
				return 0xffffffffffffffff, flagNV, nil
			}
			return 0, flagNV, nil
		case 2:
			if r >= 9223372036854775808.0 {
				return math.MaxInt64, flagNV, nil
			}
			return 0x8000000000000000, flagNV, nil
		default:
			if r >= 18446744073709551616.0 {
				return math.MaxUint64, flagNV, nil
			}
			return 0, flagNV, nil
		}
	}
	var flags uint32
	if r != v {
		flags = flagNX
	}
	switch rs2 {
	case 0:
		return uint64(int64(int32(r))), flags, nil
	case 1:
		return uint64(int64(int32(uint32(r)))), flags, nil
	case 2:
		return uint64(int64(r)), flags, nil
	default:
		return uint64(r), flags, nil
	}
}

// intRat returns the exact integer in reg read per the rs2 selector
// (0=W signed, 1=WU, 2=L signed, 3=LU), for FCVT from integer.
func intRat(reg uint64, rs2 uint32) *big.Rat {
	r := new(big.Rat)
	switch rs2 {
	case 0:
		r.SetInt64(int64(int32(reg)))
	case 1:
		r.SetUint64(uint64(uint32(reg)))
	case 2:
		r.SetInt64(int64(reg))
	default:
		r.SetUint64(reg)
	}
	return r
}

// nextUp32/nextDown32 step one ulp in the named direction on a
// finite float32 (used by the FSQRT correction in fp_exec.go).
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
