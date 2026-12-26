package cpu

// Exact floating-point execution: rounding under the instruction's
// rounding mode (with rm=DYN reading frm) and the accrued exception
// flags in fflags.
//
// Reference: The RISC-V Instruction Set Manual, Volume I, F/D
// extension chapters and IEEE 754-2008 as they cite it. The exact
// result of +, -, *, / and the fused multiply-adds is formed as a
// rational number (math/big.Rat holds every float32/float64 operand
// and their sums, products and quotients exactly), then rounded
// once to the destination format by roundRat — so the directed and
// nearest-away modes are exact, not adjustments of a nearest-even
// result, and inexactness is known exactly. FSQRT is the one
// irrational operation: a nearest-even candidate from math.Sqrt is
// corrected against its neighbours by comparing exact squares and
// midpoint squares as rationals.

import (
	"math"
	"math/big"
)

// fflags bits, in the fcsr layout.
const (
	flagNX = 0x01 // inexact
	flagUF = 0x02 // underflow
	flagOF = 0x04 // overflow
	flagDZ = 0x08 // divide by zero
	flagNV = 0x10 // invalid operation
)

func (c *CPU) raise(flags uint32) { c.FFlags |= flags & 0x1f }

// fpSpec describes one binary format's rounding grid.
type fpSpec struct {
	prec uint // significand bits, including the implicit leading 1
	emin int  // minimum exponent of a normal value
	emax int  // maximum exponent of a normal value
}

var (
	specS = fpSpec{prec: 24, emin: -126, emax: 127}
	specD = fpSpec{prec: 53, emin: -1022, emax: 1023}
)

func specFor(single bool) fpSpec {
	if single {
		return specS
	}
	return specD
}

// validRM reports whether rm (after DYN resolution) names a rounding
// mode. Modes 5 and 6 are reserved, and so is a frm of 7 when DYN
// selects it: an instruction using one is an illegal instruction.
func validRM(rm uint32) bool { return rm <= rmRMM }

// ratOf returns the exact rational value of a finite float64 (every
// float32 value is also an exact float64, so one form serves both).
func ratOf(v float64) *big.Rat { return new(big.Rat).SetFloat64(v) }

func signedInf(neg bool) float64 {
	if neg {
		return math.Inf(-1)
	}
	return math.Inf(1)
}

func signedZero(neg bool) float64 {
	if neg {
		return math.Copysign(0, -1)
	}
	return 0
}

// roundRat rounds the exact rational x to the format spec under rm
// and returns the result as a float64 (a float32 result is exact in
// float64) together with the exception flags the rounding raises:
// NX when the result differs from x, plus UF when a tiny result is
// inexact and OF (with NX) on overflow. Overflow delivers an
// infinity or the largest finite value, per the mode and sign, as
// IEEE 754 requires.
func roundRat(x *big.Rat, rm uint32, spec fpSpec) (float64, uint32) {
	if x.Sign() == 0 {
		return 0, 0
	}
	neg := x.Sign() < 0
	abs := new(big.Rat).Abs(x)
	num, den := abs.Num(), abs.Denom() // both positive

	// e = floor(log2(abs)): 2^e <= abs < 2^(e+1).
	e := num.BitLen() - den.BitLen()
	if cmpPow2(num, den, e) < 0 {
		e--
	}
	// Spacing of the rounding grid at this magnitude: normals carry
	// prec significand bits; below emin the grid is the subnormal
	// spacing, fixed by emin.
	k := spec.emin - int(spec.prec) + 1
	if e >= spec.emin {
		k = e - int(spec.prec) + 1
	}
	// scaled = abs / 2^k, an exact rational; round it to an integer.
	sn, sd := new(big.Int).Set(num), new(big.Int).Set(den)
	if k >= 0 {
		sd.Lsh(sd, uint(k))
	} else {
		sn.Lsh(sn, uint(-k))
	}
	m, rem := new(big.Int), new(big.Int)
	m.QuoRem(sn, sd, rem)
	inexact := rem.Sign() != 0
	if inexact && roundUp(m, rem, sd, rm, neg) {
		m.Add(m, big.NewInt(1))
	}
	if m.Sign() == 0 {
		// A nonzero value rounded to zero: tiny and inexact.
		return signedZero(neg), flagUF | flagNX
	}
	if m.BitLen() > int(spec.prec) {
		// Rounding carried out of the significand: 2^prec becomes
		// 2^(prec-1) one grid step coarser.
		m.Rsh(m, 1)
		k++
	}
	er := k + m.BitLen() - 1 // exponent of the rounded result
	if er > spec.emax {
		return overflowResult(rm, neg, spec), flagOF | flagNX
	}
	r := math.Ldexp(float64(m.Uint64()), k)
	var flags uint32
	if inexact {
		flags |= flagNX
		if er < spec.emin {
			flags |= flagUF
		}
	}
	if neg {
		r = -r
	}
	return r, flags
}

// cmpPow2 compares num/den with 2^e, returning -1, 0 or +1.
func cmpPow2(num, den *big.Int, e int) int {
	l, r := new(big.Int).Set(num), new(big.Int).Set(den)
	if e >= 0 {
		r.Lsh(r, uint(e))
	} else {
		l.Lsh(l, uint(-e))
	}
	return l.Cmp(r)
}

// roundUp decides whether the truncated scaled value must step one
// grid unit away from zero, given the remainder rem/sd (both
// positive, rem < sd) and the rounding mode. neg is the sign of the
// exact result.
func roundUp(m, rem, sd *big.Int, rm uint32, neg bool) bool {
	switch rm {
	case rmRTZ:
		return false
	case rmRDN:
		return neg
	case rmRUP:
		return !neg
	}
	// Nearest modes: compare 2*rem with sd.
	cmp := new(big.Int).Lsh(rem, 1).Cmp(sd)
	if cmp != 0 {
		return cmp > 0
	}
	if rm == rmRMM {
		return true // tie: away from zero
	}
	return m.Bit(0) == 1 // RNE tie: to even
}

// overflowResult is the value an overflowing rounding delivers: an
// infinity for the nearest modes, the largest finite value for
// toward-zero, and whichever of the two the direction selects for
// the directed modes.
func overflowResult(rm uint32, neg bool, spec fpSpec) float64 {
	maxFinite := math.Ldexp(float64(uint64(1)<<spec.prec-1), spec.emax-int(spec.prec)+1)
	v := math.Inf(1)
	switch rm {
	case rmRTZ:
		v = maxFinite
	case rmRDN:
		if !neg {
			v = maxFinite
		}
	case rmRUP:
		if neg {
			v = maxFinite
		}
	}
	if neg {
		return -v
	}
	return v
}

// nextGrid steps one grid unit from a non-negative finite v in the
// named direction, for the FSQRT correction below.
func nextGrid(v float64, up bool, single bool) float64 {
	if single {
		f := float32(v)
		if up {
			return float64(nextUp32(f))
		}
		if f == 0 {
			return 0
		}
		return float64(math.Float32frombits(math.Float32bits(f) - 1))
	}
	b := math.Float64bits(v)
	if up {
		return math.Float64frombits(b + 1)
	}
	if b == 0 {
		return 0
	}
	return math.Float64frombits(b - 1)
}

// sqrtRound rounds sqrt(x) (x a positive finite rational, the exact
// operand) under rm. cand is the nearest-even candidate from the
// host sqrt; exact comparisons of squares decide whether cand or
// the neighbour in the true root's direction is the correctly
// rounded result, and a square equal to x is exact.
func sqrtRound(x *big.Rat, cand float64, rm uint32, single bool) (float64, uint32) {
	candRat := ratOf(cand)
	cmp := new(big.Rat).Mul(candRat, candRat).Cmp(x)
	if cmp == 0 {
		return cand, 0
	}
	var neighbour float64
	if cmp < 0 { // cand^2 < x: the root is above cand
		neighbour = nextGrid(cand, true, single)
	} else {
		neighbour = nextGrid(cand, false, single)
	}
	if math.IsInf(neighbour, 0) {
		return cand, flagNX
	}
	// The midpoint between cand and neighbour decides the nearest
	// modes: compare its square with x.
	nRat := ratOf(neighbour)
	sum := new(big.Rat).Add(candRat, nRat)
	midSq := new(big.Rat).Quo(new(big.Rat).Mul(sum, sum), big.NewRat(4, 1))
	aboveMid := midSq.Cmp(x) < 0 // x > mid^2: the root is above the midpoint
	tie := midSq.Cmp(x) == 0
	chooseNeighbour := false
	neighbourAbove := cmp < 0
	switch rm {
	case rmRTZ, rmRDN: // the root is positive: both truncate downward
		chooseNeighbour = cmp > 0
	case rmRUP:
		chooseNeighbour = cmp < 0
	case rmRMM:
		// Nearest, ties to the larger magnitude: above the midpoint
		// the result steps toward the neighbour only when the
		// neighbour is the upper one; on a tie the upper wins.
		if neighbourAbove {
			chooseNeighbour = aboveMid || tie
		} else {
			chooseNeighbour = !aboveMid && !tie
		}
	case rmRNE:
		if tie {
			chooseNeighbour = !isEvenGrid(cand, single)
		} else if neighbourAbove {
			chooseNeighbour = aboveMid
		} else {
			chooseNeighbour = !aboveMid
		}
	}
	if chooseNeighbour {
		return neighbour, flagNX
	}
	return cand, flagNX
}

// isEvenGrid reports whether v's stored significand is even, used
// for the sqrt nearest-even tie.
func isEvenGrid(v float64, single bool) bool {
	if single {
		return math.Float32bits(float32(v))&1 == 0
	}
	return math.Float64bits(v)&1 == 0
}

// isSNaN32/isSNaN64 report whether the raw bits are a signaling NaN
// (exponent all ones, fraction nonzero, quiet bit clear).
func isSNaN32(b uint32) bool {
	return b&0x7f800000 == 0x7f800000 && b&0x7fffff != 0 && b&0x400000 == 0
}

func isSNaN64(b uint64) bool {
	return b&0x7ff0000000000000 == 0x7ff0000000000000 && b&0xfffffffffffff != 0 && b&0x8000000000000 == 0
}

// arithResult carries a binary-operation result back to the
// decoder: the value as a float64 (exact for float32 results too),
// the flags raised, and whether to deliver the canonical NaN.
type arithResult struct {
	v     float64
	flags uint32
	nan   bool
}

// binaryArith evaluates +, -, * or / exactly for operands whose
// special cases it handles first. a and b are the operand values
// (float32 operands already widened exactly to float64), aSNaN and
// bSNaN their signaling-NaN status from the raw registers, and rm
// the resolved rounding mode.
func binaryArith(op byte, single bool, a, b float64, aSNaN, bSNaN bool, rm uint32) arithResult {
	spec := specFor(single)
	if aSNaN || bSNaN {
		return arithResult{nan: true, flags: flagNV}
	}
	if math.IsNaN(a) || math.IsNaN(b) {
		return arithResult{nan: true}
	}
	if op == '-' {
		b = -b // flips Inf and the sign of zero; NaN handled above
		op = '+'
	}
	aInf, bInf := math.IsInf(a, 0), math.IsInf(b, 0)
	aZero, bZero := a == 0, b == 0
	signA, signB := math.Signbit(a), math.Signbit(b)
	switch op {
	case '+':
		if aInf || bInf {
			if aInf && bInf && signA != signB {
				return arithResult{nan: true, flags: flagNV} // Inf + -Inf
			}
			if aInf {
				return arithResult{v: signedInf(signA)}
			}
			return arithResult{v: signedInf(signB)}
		}
		if aZero && bZero {
			if signA == signB {
				return arithResult{v: signedZero(signA)}
			}
			return arithResult{v: signedZero(rm == rmRDN)}
		}
		exact := new(big.Rat).Add(ratOf(a), ratOf(b))
		if exact.Sign() == 0 {
			// Exact cancellation: +0, except -0 under RDN.
			return arithResult{v: signedZero(rm == rmRDN)}
		}
		v, flags := roundRat(exact, rm, spec)
		return arithResult{v: v, flags: flags}
	case '*':
		if (aInf && bZero) || (bInf && aZero) {
			return arithResult{nan: true, flags: flagNV}
		}
		if aInf || bInf {
			return arithResult{v: signedInf(signA != signB)}
		}
		if aZero || bZero {
			return arithResult{v: signedZero(signA != signB)}
		}
		exact := new(big.Rat).Mul(ratOf(a), ratOf(b))
		v, flags := roundRat(exact, rm, spec)
		return arithResult{v: v, flags: flags}
	case '/':
		if (aZero && bZero) || (aInf && bInf) {
			return arithResult{nan: true, flags: flagNV}
		}
		if aInf {
			return arithResult{v: signedInf(signA != signB)}
		}
		if bInf {
			return arithResult{v: signedZero(signA != signB)}
		}
		if bZero {
			return arithResult{v: signedInf(signA != signB), flags: flagDZ}
		}
		if aZero {
			return arithResult{v: signedZero(signA != signB)}
		}
		exact := new(big.Rat).Quo(ratOf(a), ratOf(b))
		v, flags := roundRat(exact, rm, spec)
		return arithResult{v: v, flags: flags}
	}
	return arithResult{nan: true, flags: flagNV}
}
