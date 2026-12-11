// Package cpu implements the RV64I base integer instruction set, the
// RV64M multiply/divide extension, the RV64A atomic extension, and RVC
// compressed instructions, executed one instruction at a time.
//
// Reference: The RISC-V Instruction Set Manual, Volume I: Unprivileged
// ISA (RV32I/RV64I including the widening rules, RV64M, RV64A, the
// C extension's compressed instruction formats, and the F/D
// floating-point extensions, implemented in fp.go).
package cpu

import (
	"fmt"
	"math/bits"

	"github.com/sdotdevjp/rish/internal/memory"
)

// StepKind tells the outer loop what one executed instruction wants.
type StepKind int

const (
	Continue StepKind = iota
	// Ecall: a7 holds the Linux syscall number, a0..a5 the arguments.
	Ecall
	// Ebreak: debugger breakpoint; treated as a stop for now.
	Ebreak
)

// CPU holds the hart state: 32 general registers, 32 floating-point
// registers (raw bits; FLW results are NaN-boxed as the spec
// requires) and the program counter.
type CPU struct {
	Regs  [32]uint64 // x0 is hardwired to zero: writes to it are discarded.
	FRegs [32]uint64
	PC    uint64
	// The fcsr fields, kept separately as the frm and fflags CSRs
	// present them. Execution never sets FFlags (the accrued
	// exception flags are not tracked); guests can still write both
	// through the CSR instructions, and FRM steers conversions that
	// use the dynamic rounding mode.
	FRM    uint32
	FFlags uint32
	// LR/SC reservation. There is one hart, so a reservation is just
	// the address of the last LR that no SC has consumed yet.
	reservAddr  uint64
	reservValid bool
}

func New(pc uint64) *CPU {
	return &CPU{PC: pc}
}

func (c *CPU) Reg(i uint) uint64 {
	if i == 0 {
		return 0
	}
	return c.Regs[i]
}

func (c *CPU) SetReg(i uint, v uint64) {
	if i != 0 {
		c.Regs[i] = v
	}
}

func illegal(pc uint64, insn uint32) error {
	return fmt.Errorf("illegal instruction %#010x at pc=%#x", insn, pc)
}

// Step fetches, decodes and executes exactly one instruction.
func (c *CPU) Step(mem *memory.Memory) (StepKind, error) {
	if c.PC%2 != 0 {
		return Continue, fmt.Errorf("misaligned pc=%#x", c.PC)
	}
	half, err := mem.ReadUint16(c.PC)
	if err != nil {
		return Continue, err
	}
	if half&0x3 != 0x3 {
		return c.stepCompressed(half, mem)
	}
	insn, err := mem.ReadUint32(c.PC)
	if err != nil {
		return Continue, err
	}
	opcode := insn & 0x7f
	rd := uint((insn >> 7) & 0x1f)
	funct3 := (insn >> 12) & 0x7
	rs1 := uint((insn >> 15) & 0x1f)
	rs2 := uint((insn >> 20) & 0x1f)
	funct7 := (insn >> 25) & 0x7f
	nextPC := c.PC + 4
	result := Continue

	switch opcode {
	case 0x37: // LUI
		c.SetReg(rd, uint64(int64(immU(insn))))
	case 0x17: // AUIPC
		c.SetReg(rd, c.PC+uint64(int64(immU(insn))))
	case 0x6f: // JAL
		c.SetReg(rd, nextPC)
		nextPC = c.PC + uint64(immJ(insn))
	case 0x67: // JALR
		if funct3 != 0 {
			return Continue, illegal(c.PC, insn)
		}
		target := (c.Reg(rs1) + uint64(immI(insn))) &^ 1
		c.SetReg(rd, nextPC)
		nextPC = target
	case 0x63: // Branches
		a, b := c.Reg(rs1), c.Reg(rs2)
		var taken bool
		switch funct3 {
		case 0: // BEQ
			taken = a == b
		case 1: // BNE
			taken = a != b
		case 4: // BLT
			taken = int64(a) < int64(b)
		case 5: // BGE
			taken = int64(a) >= int64(b)
		case 6: // BLTU
			taken = a < b
		case 7: // BGEU
			taken = a >= b
		default:
			return Continue, illegal(c.PC, insn)
		}
		if taken {
			nextPC = c.PC + uint64(immB(insn))
		}
	case 0x03: // Loads
		addr := c.Reg(rs1) + uint64(immI(insn))
		var v uint64
		switch funct3 {
		case 0: // LB
			x, err := mem.ReadUint8(addr)
			if err != nil {
				return Continue, err
			}
			v = uint64(int64(int8(x)))
		case 1: // LH
			x, err := mem.ReadUint16(addr)
			if err != nil {
				return Continue, err
			}
			v = uint64(int64(int16(x)))
		case 2: // LW
			x, err := mem.ReadUint32(addr)
			if err != nil {
				return Continue, err
			}
			v = uint64(int64(int32(x)))
		case 3: // LD
			x, err := mem.ReadUint64(addr)
			if err != nil {
				return Continue, err
			}
			v = x
		case 4: // LBU
			x, err := mem.ReadUint8(addr)
			if err != nil {
				return Continue, err
			}
			v = uint64(x)
		case 5: // LHU
			x, err := mem.ReadUint16(addr)
			if err != nil {
				return Continue, err
			}
			v = uint64(x)
		case 6: // LWU
			x, err := mem.ReadUint32(addr)
			if err != nil {
				return Continue, err
			}
			v = uint64(x)
		default:
			return Continue, illegal(c.PC, insn)
		}
		c.SetReg(rd, v)
	case 0x23: // Stores
		addr := c.Reg(rs1) + uint64(immS(insn))
		v := c.Reg(rs2)
		var err error
		switch funct3 {
		case 0: // SB
			err = mem.WriteUint8(addr, uint8(v))
		case 1: // SH
			err = mem.WriteUint16(addr, uint16(v))
		case 2: // SW
			err = mem.WriteUint32(addr, uint32(v))
		case 3: // SD
			err = mem.WriteUint64(addr, v)
		default:
			return Continue, illegal(c.PC, insn)
		}
		if err != nil {
			return Continue, err
		}
	case 0x13: // OP-IMM
		a := c.Reg(rs1)
		imm := immI(insn)
		shamt := (insn >> 20) & 0x3f
		var v uint64
		switch funct3 {
		case 0: // ADDI
			v = a + uint64(imm)
		case 1: // SLLI
			if insn>>26 != 0 {
				return Continue, illegal(c.PC, insn)
			}
			v = a << shamt
		case 2: // SLTI
			if int64(a) < imm {
				v = 1
			}
		case 3: // SLTIU
			if a < uint64(imm) {
				v = 1
			}
		case 4: // XORI
			v = a ^ uint64(imm)
		case 5:
			switch insn >> 26 {
			case 0: // SRLI
				v = a >> shamt
			case 0x10: // SRAI
				v = uint64(int64(a) >> shamt)
			default:
				return Continue, illegal(c.PC, insn)
			}
		case 6: // ORI
			v = a | uint64(imm)
		case 7: // ANDI
			v = a & uint64(imm)
		}
		c.SetReg(rd, v)
	case 0x1b: // OP-IMM-32 (RV64 W-forms with immediate)
		a := c.Reg(rs1)
		imm := immI(insn)
		shamt := (insn >> 20) & 0x1f
		var v uint64
		switch funct3 {
		case 0: // ADDIW
			v = uint64(int64(int32(a) + int32(imm)))
		case 1: // SLLIW
			if funct7 != 0 {
				return Continue, illegal(c.PC, insn)
			}
			v = uint64(int64(int32(a << shamt)))
		case 5:
			switch funct7 {
			case 0: // SRLIW
				v = uint64(int64(int32(uint32(a) >> shamt)))
			case 0x20: // SRAIW
				v = uint64(int64(int32(a) >> shamt))
			default:
				return Continue, illegal(c.PC, insn)
			}
		default:
			return Continue, illegal(c.PC, insn)
		}
		c.SetReg(rd, v)
	case 0x33: // OP (register-register, 64-bit)
		a, b := c.Reg(rs1), c.Reg(rs2)
		var v uint64
		switch {
		case funct3 == 0 && funct7 == 0x00: // ADD
			v = a + b
		case funct3 == 0 && funct7 == 0x20: // SUB
			v = a - b
		case funct3 == 1 && funct7 == 0x00: // SLL
			v = a << (b & 0x3f)
		case funct3 == 2 && funct7 == 0x00: // SLT
			if int64(a) < int64(b) {
				v = 1
			}
		case funct3 == 3 && funct7 == 0x00: // SLTU
			if a < b {
				v = 1
			}
		case funct3 == 4 && funct7 == 0x00: // XOR
			v = a ^ b
		case funct3 == 5 && funct7 == 0x00: // SRL
			v = a >> (b & 0x3f)
		case funct3 == 5 && funct7 == 0x20: // SRA
			v = uint64(int64(a) >> (b & 0x3f))
		case funct3 == 6 && funct7 == 0x00: // OR
			v = a | b
		case funct3 == 7 && funct7 == 0x00: // AND
			v = a & b
		case funct7 == 0x01: // RV64M
			v = mulDiv(funct3, a, b)
		default:
			return Continue, illegal(c.PC, insn)
		}
		c.SetReg(rd, v)
	case 0x3b: // OP-32 (register-register W-forms and RV64M W-forms)
		a, b := c.Reg(rs1), c.Reg(rs2)
		var v uint64
		switch {
		case funct3 == 0 && funct7 == 0x00: // ADDW
			v = uint64(int64(int32(a) + int32(b)))
		case funct3 == 0 && funct7 == 0x20: // SUBW
			v = uint64(int64(int32(a) - int32(b)))
		case funct3 == 1 && funct7 == 0x00: // SLLW
			v = uint64(int64(int32(a << (b & 0x1f))))
		case funct3 == 5 && funct7 == 0x00: // SRLW
			v = uint64(int64(int32(uint32(a) >> (b & 0x1f))))
		case funct3 == 5 && funct7 == 0x20: // SRAW
			v = uint64(int64(int32(a) >> (b & 0x1f)))
		case funct7 == 0x01 && (funct3 == 0 || funct3 >= 4): // RV64M W-forms
			v = mulDivW(funct3, a, b)
		default:
			return Continue, illegal(c.PC, insn)
		}
		c.SetReg(rd, v)
	case 0x2f: // AMO (RV64A): LR/SC and atomic read-modify-write
		addr := c.Reg(rs1)
		funct5 := funct7 >> 2 // aq/rl bits are ordering hints only here
		if funct3 != 2 && funct3 != 3 {
			return Continue, illegal(c.PC, insn)
		}
		word := funct3 == 2
		load := func() (uint64, error) {
			if word {
				x, err := mem.ReadUint32(addr)
				return uint64(int64(int32(x))), err
			}
			return mem.ReadUint64(addr)
		}
		store := func(v uint64) error {
			if word {
				return mem.WriteUint32(addr, uint32(v))
			}
			return mem.WriteUint64(addr, v)
		}
		switch funct5 {
		case 2: // LR.W / LR.D
			if rs2 != 0 {
				return Continue, illegal(c.PC, insn)
			}
			v, err := load()
			if err != nil {
				return Continue, err
			}
			c.reservAddr, c.reservValid = addr, true
			c.SetReg(rd, v)
		case 3: // SC.W / SC.D
			ok := c.reservValid && c.reservAddr == addr
			c.reservValid = false
			if !ok {
				c.SetReg(rd, 1)
				break
			}
			if err := store(c.Reg(rs2)); err != nil {
				return Continue, err
			}
			c.SetReg(rd, 0)
		case 0, 1, 4, 8, 12, 16, 17, 20, 21: // AMOADD/SWAP/XOR/OR/AND/MIN/MAX/MINU/MAXU
			old, err := load()
			if err != nil {
				return Continue, err
			}
			src := c.Reg(rs2)
			var v uint64
			if word {
				a, b := int32(old), int32(src)
				ua, ub := uint32(old), uint32(src)
				var r int32
				switch funct5 {
				case 0:
					r = a + b
				case 1:
					r = b
				case 4:
					r = a ^ b
				case 8:
					r = a | b
				case 12:
					r = a & b
				case 16:
					if a < b {
						r = a
					} else {
						r = b
					}
				case 17:
					if a > b {
						r = a
					} else {
						r = b
					}
				case 20:
					r = int32(min(ua, ub))
				case 21:
					r = int32(max(ua, ub))
				}
				v = uint64(int64(r))
			} else {
				a, b := int64(old), int64(src)
				switch funct5 {
				case 0:
					v = old + src
				case 1:
					v = src
				case 4:
					v = old ^ src
				case 8:
					v = old | src
				case 12:
					v = old & src
				case 16:
					v = uint64(min(a, b))
				case 17:
					v = uint64(max(a, b))
				case 20:
					v = min(old, src)
				case 21:
					v = max(old, src)
				}
			}
			if err := store(v); err != nil {
				return Continue, err
			}
			c.SetReg(rd, old)
		default:
			return Continue, illegal(c.PC, insn)
		}
	case 0x07: // LOAD-FP: FLW / FLD
		addr := c.Reg(rs1) + uint64(immI(insn))
		switch funct3 {
		case 2: // FLW: the result is NaN-boxed in the 64-bit register
			x, err := mem.ReadUint32(addr)
			if err != nil {
				return Continue, err
			}
			c.FRegs[rd] = uint64(x) | ^uint64(0xffffffff)
		case 3: // FLD
			x, err := mem.ReadUint64(addr)
			if err != nil {
				return Continue, err
			}
			c.FRegs[rd] = x
		default:
			return Continue, illegal(c.PC, insn)
		}
	case 0x27: // STORE-FP: FSW / FSD
		addr := c.Reg(rs1) + uint64(immS(insn))
		var err error
		switch funct3 {
		case 2: // FSW
			err = mem.WriteUint32(addr, uint32(c.FRegs[rs2]))
		case 3: // FSD
			err = mem.WriteUint64(addr, c.FRegs[rs2])
		default:
			return Continue, illegal(c.PC, insn)
		}
		if err != nil {
			return Continue, err
		}
	case 0x53: // OP-FP (RV64F/RV64D arithmetic, conversions, compares)
		if err := c.stepFP(insn, rd, funct3, rs1, rs2, funct7); err != nil {
			return Continue, err
		}
	case 0x43, 0x47, 0x4b, 0x4f: // FMADD / FMSUB / FNMSUB / FNMADD
		if err := c.stepFMA(insn); err != nil {
			return Continue, err
		}
	case 0x0f: // FENCE / FENCE.I: no-ops in a single-hart interpreter
	case 0x73: // SYSTEM: ECALL/EBREAK, and CSR access to fcsr/frm/fflags
		if funct3 == 0 {
			switch insn >> 20 {
			case 0:
				result = Ecall
			case 1:
				result = Ebreak
			default:
				return Continue, illegal(c.PC, insn)
			}
			break
		}
		if err := c.stepCSR(insn, rd, funct3, rs1); err != nil {
			return Continue, err
		}
	default:
		return Continue, illegal(c.PC, insn)
	}

	c.PC = nextPC
	return result, nil
}

// mulDiv executes the RV64M instructions selected by funct3.
// Division by zero and signed overflow follow the RISC-V spec: the
// quotient is all ones (DIV/DIVU) or the dividend (overflow), and the
// remainder is the dividend.
func mulDiv(funct3 uint32, a, b uint64) uint64 {
	switch funct3 {
	case 0: // MUL
		return a * b
	case 1: // MULH (signed x signed)
		hi, _ := bits.Mul64(a, b)
		if int64(a) < 0 {
			hi -= b
		}
		if int64(b) < 0 {
			hi -= a
		}
		return hi
	case 2: // MULHSU (signed x unsigned)
		hi, _ := bits.Mul64(a, b)
		if int64(a) < 0 {
			hi -= b
		}
		return hi
	case 3: // MULHU
		hi, _ := bits.Mul64(a, b)
		return hi
	case 4: // DIV
		if b == 0 {
			return ^uint64(0)
		}
		if a == 1<<63 && int64(b) == -1 {
			return a
		}
		return uint64(int64(a) / int64(b))
	case 5: // DIVU
		if b == 0 {
			return ^uint64(0)
		}
		return a / b
	case 6: // REM
		if b == 0 {
			return a
		}
		if a == 1<<63 && int64(b) == -1 {
			return 0
		}
		return uint64(int64(a) % int64(b))
	case 7: // REMU
		if b == 0 {
			return a
		}
		return a % b
	}
	return 0
}

// mulDivW is mulDiv for the 32-bit W-forms: operands are taken from the
// low 32 bits and the result is sign-extended from 32 bits.
func mulDivW(funct3 uint32, a, b uint64) uint64 {
	sa, sb := int32(a), int32(b)
	ua, ub := uint32(a), uint32(b)
	var r int32
	switch funct3 {
	case 0: // MULW
		r = sa * sb
	case 4: // DIVW
		if sb == 0 {
			r = -1
		} else if sa == -1<<31 && sb == -1 {
			r = sa
		} else {
			r = sa / sb
		}
	case 5: // DIVUW
		if ub == 0 {
			r = -1
		} else {
			r = int32(ua / ub)
		}
	case 6: // REMW
		if sb == 0 {
			r = sa
		} else if sa == -1<<31 && sb == -1 {
			r = 0
		} else {
			r = sa % sb
		}
	case 7: // REMUW
		if ub == 0 {
			r = sa
		} else {
			r = int32(ua % ub)
		}
	default:
		r = 0
	}
	return uint64(int64(r))
}

// stepCompressed decodes and executes one 16-bit RVC instruction.
// The compressed register fields (rs1'/rs2'/rd') name x8..x15 for
// integer registers and f8..f15 for FP loads/stores.
func (c *CPU) stepCompressed(insn uint16, mem *memory.Memory) (StepKind, error) {
	pc := c.PC
	nextPC := pc + 2
	rd := uint((insn >> 7) & 0x1f)
	rs2 := uint((insn >> 2) & 0x1f)
	rp1 := uint(8 + ((insn >> 7) & 0x7)) // rs1'/rd' in CL/CA formats
	rp2 := uint(8 + ((insn >> 2) & 0x7)) // rs2'/rd' in CL/CS formats
	funct3 := (insn >> 13) & 0x7
	// 6-bit signed immediate used by CI formats: [5]=insn[12], [4:0]=insn[6:2].
	imm6 := int64(int8((insn>>7)&0x20|((insn>>2)&0x1f))<<2) >> 2

	illegal := func() (StepKind, error) {
		return Continue, fmt.Errorf("illegal compressed instruction %#06x at pc=%#x", insn, pc)
	}

	switch insn & 0x3 {
	case 0: // Quadrant 0: loads, stores, stack-relative add
		// uimm for word (scale 4) and doubleword (scale 8) forms.
		uimmW := uint64(((insn>>10)&0x7)<<3 | ((insn>>6)&0x1)<<2 | ((insn>>5)&0x1)<<6)
		uimmD := uint64(((insn>>10)&0x7)<<3 | ((insn>>5)&0x3)<<6)
		switch funct3 {
		case 0: // C.ADDI4SPN
			imm := uint64(((insn>>11)&0x3)<<4 | ((insn>>7)&0xf)<<6 | ((insn>>6)&0x1)<<2 | ((insn>>5)&0x1)<<3)
			if imm == 0 {
				return illegal()
			}
			c.SetReg(rp2, c.Reg(2)+imm)
		case 1: // C.FLD
			x, err := mem.ReadUint64(c.Reg(rp1) + uimmD)
			if err != nil {
				return Continue, err
			}
			c.FRegs[rp2] = x
		case 2: // C.LW
			x, err := mem.ReadUint32(c.Reg(rp1) + uimmW)
			if err != nil {
				return Continue, err
			}
			c.SetReg(rp2, uint64(int64(int32(x))))
		case 3: // C.LD
			x, err := mem.ReadUint64(c.Reg(rp1) + uimmD)
			if err != nil {
				return Continue, err
			}
			c.SetReg(rp2, x)
		case 5: // C.FSD
			if err := mem.WriteUint64(c.Reg(rp1)+uimmD, c.FRegs[rp2]); err != nil {
				return Continue, err
			}
		case 6: // C.SW
			if err := mem.WriteUint32(c.Reg(rp1)+uimmW, uint32(c.Reg(rp2))); err != nil {
				return Continue, err
			}
		case 7: // C.SD
			if err := mem.WriteUint64(c.Reg(rp1)+uimmD, c.Reg(rp2)); err != nil {
				return Continue, err
			}
		default: // reserved
			return illegal()
		}
	case 1: // Quadrant 1: ALU, jumps, branches
		switch funct3 {
		case 0: // C.ADDI (C.NOP when rd=0, imm=0)
			c.SetReg(rd, c.Reg(rd)+uint64(imm6))
		case 1: // C.ADDIW (RV64; C.JAL on RV32)
			if rd == 0 {
				return illegal()
			}
			c.SetReg(rd, uint64(int64(int32(c.Reg(rd))+int32(imm6))))
		case 2: // C.LI
			c.SetReg(rd, uint64(imm6))
		case 3:
			if rd == 2 { // C.ADDI16SP
				v := ((insn>>12)&0x1)<<9 |
					((insn>>3)&0x3)<<7 |
					((insn>>5)&0x1)<<6 |
					((insn>>2)&0x1)<<5 |
					((insn>>6)&0x1)<<4
				imm := int64(int16(v<<6)) >> 6
				if imm == 0 {
					return illegal()
				}
				c.SetReg(2, c.Reg(2)+uint64(imm))
			} else { // C.LUI
				if rd == 0 || imm6 == 0 {
					return illegal()
				}
				c.SetReg(rd, uint64(imm6<<12))
			}
		case 4:
			switch (insn >> 10) & 0x3 {
			case 0: // C.SRLI
				shamt := uint(((insn>>12)&0x1)<<5 | ((insn >> 2) & 0x1f))
				c.SetReg(rp1, c.Reg(rp1)>>shamt)
			case 1: // C.SRAI
				shamt := uint(((insn>>12)&0x1)<<5 | ((insn >> 2) & 0x1f))
				c.SetReg(rp1, uint64(int64(c.Reg(rp1))>>shamt))
			case 2: // C.ANDI
				c.SetReg(rp1, c.Reg(rp1)&uint64(imm6))
			case 3:
				a, b := c.Reg(rp1), c.Reg(rp2)
				switch funct2 := (insn >> 5) & 0x3; {
				case (insn>>12)&1 == 0 && funct2 == 0: // C.SUB
					c.SetReg(rp1, a-b)
				case (insn>>12)&1 == 0 && funct2 == 1: // C.XOR
					c.SetReg(rp1, a^b)
				case (insn>>12)&1 == 0 && funct2 == 2: // C.OR
					c.SetReg(rp1, a|b)
				case (insn>>12)&1 == 0 && funct2 == 3: // C.AND
					c.SetReg(rp1, a&b)
				case (insn>>12)&1 == 1 && funct2 == 0: // C.SUBW
					c.SetReg(rp1, uint64(int64(int32(a)-int32(b))))
				case (insn>>12)&1 == 1 && funct2 == 1: // C.ADDW
					c.SetReg(rp1, uint64(int64(int32(a)+int32(b))))
				default:
					return illegal()
				}
			}
		case 5: // C.J
			off := int64(int16(cjOffset(insn))<<4) >> 4
			nextPC = pc + uint64(off)
		case 6, 7: // C.BEQZ / C.BNEZ
			off := int64(int16(cbOffset(insn))<<7) >> 7
			eq := c.Reg(rp1) == 0
			if eq == (funct3 == 6) {
				nextPC = pc + uint64(off)
			}
		}
	case 2: // Quadrant 2: shifts, stack loads/stores, jumps by register
		switch funct3 {
		case 0: // C.SLLI
			if rd == 0 {
				return illegal()
			}
			shamt := uint(((insn>>12)&0x1)<<5 | ((insn >> 2) & 0x1f))
			c.SetReg(rd, c.Reg(rd)<<shamt)
		case 1: // C.FLDSP
			imm := uint64(((insn>>12)&0x1)<<5 | ((insn>>5)&0x3)<<3 | ((insn>>2)&0x7)<<6)
			x, err := mem.ReadUint64(c.Reg(2) + imm)
			if err != nil {
				return Continue, err
			}
			c.FRegs[rd] = x
		case 2: // C.LWSP
			if rd == 0 {
				return illegal()
			}
			imm := uint64(((insn>>12)&0x1)<<5 | ((insn>>4)&0x7)<<2 | ((insn>>2)&0x3)<<6)
			x, err := mem.ReadUint32(c.Reg(2) + imm)
			if err != nil {
				return Continue, err
			}
			c.SetReg(rd, uint64(int64(int32(x))))
		case 3: // C.LDSP
			if rd == 0 {
				return illegal()
			}
			imm := uint64(((insn>>12)&0x1)<<5 | ((insn>>5)&0x3)<<3 | ((insn>>2)&0x7)<<6)
			x, err := mem.ReadUint64(c.Reg(2) + imm)
			if err != nil {
				return Continue, err
			}
			c.SetReg(rd, x)
		case 4:
			switch {
			case (insn>>12)&1 == 0 && rs2 == 0: // C.JR
				if rd == 0 {
					return illegal()
				}
				nextPC = c.Reg(rd)
			case (insn>>12)&1 == 0: // C.MV
				c.SetReg(rd, c.Reg(rs2))
			case (insn>>12)&1 == 1 && rs2 == 0 && rd == 0: // C.EBREAK
				c.PC = nextPC
				return Ebreak, nil
			case (insn>>12)&1 == 1 && rs2 == 0: // C.JALR
				target := c.Reg(rd)
				c.SetReg(1, nextPC)
				nextPC = target
			default: // C.ADD
				c.SetReg(rd, c.Reg(rd)+c.Reg(rs2))
			}
		case 5: // C.FSDSP
			imm := uint64(((insn>>10)&0x7)<<3 | ((insn>>7)&0x7)<<6)
			if err := mem.WriteUint64(c.Reg(2)+imm, c.FRegs[rs2]); err != nil {
				return Continue, err
			}
		case 6: // C.SWSP
			imm := uint64(((insn>>9)&0xf)<<2 | ((insn>>7)&0x3)<<6)
			if err := mem.WriteUint32(c.Reg(2)+imm, uint32(c.Reg(rs2))); err != nil {
				return Continue, err
			}
		case 7: // C.SDSP
			imm := uint64(((insn>>10)&0x7)<<3 | ((insn>>7)&0x7)<<6)
			if err := mem.WriteUint64(c.Reg(2)+imm, c.Reg(rs2)); err != nil {
				return Continue, err
			}
		default: // reserved
			return illegal()
		}
	default:
		return illegal()
	}
	c.PC = nextPC
	return Continue, nil
}

// cjOffset reassembles the C.J immediate bits (before sign extension).
func cjOffset(insn uint16) uint16 {
	return ((insn>>12)&0x1)<<11 |
		((insn>>11)&0x1)<<4 |
		((insn>>9)&0x3)<<8 |
		((insn>>8)&0x1)<<10 |
		((insn>>7)&0x1)<<6 |
		((insn>>6)&0x1)<<7 |
		((insn>>3)&0x7)<<1 |
		((insn>>2)&0x1)<<5
}

// cbOffset reassembles the C.BEQZ/C.BNEZ immediate bits.
func cbOffset(insn uint16) uint16 {
	return ((insn>>12)&0x1)<<8 |
		((insn>>10)&0x3)<<3 |
		((insn>>5)&0x3)<<6 |
		((insn>>3)&0x3)<<1 |
		((insn>>2)&0x1)<<5
}

func signExtend(v uint32, bits uint) int64 {
	shift := 32 - bits
	return int64(int32(v<<shift) >> shift)
}

// immI: I-type immediate, insn[31:20]
func immI(insn uint32) int64 { return signExtend(insn>>20, 12) }

// immS: S-type immediate, insn[31:25] ++ insn[11:7]
func immS(insn uint32) int64 {
	return signExtend(((insn>>25)<<5)|((insn>>7)&0x1f), 12)
}

// immB: B-type immediate
func immB(insn uint32) int64 {
	v := (((insn >> 31) & 1) << 12) |
		(((insn >> 7) & 1) << 11) |
		(((insn >> 25) & 0x3f) << 5) |
		(((insn >> 8) & 0xf) << 1)
	return signExtend(v, 13)
}

// immU: U-type immediate, insn[31:12] << 12, as a signed 32-bit value
func immU(insn uint32) int32 { return int32(insn & 0xfffff000) }

// immJ: J-type immediate
func immJ(insn uint32) int64 {
	v := (((insn >> 31) & 1) << 20) |
		(((insn >> 12) & 0xff) << 12) |
		(((insn >> 20) & 1) << 11) |
		(((insn >> 21) & 0x3ff) << 1)
	return signExtend(v, 21)
}

// Tiny instruction encoders, used by tests and the built-in guest program.

func EncodeI(opcode, rd, funct3, rs1 uint32, imm int32) uint32 {
	return ((uint32(imm)&0xfff)<<20 | rs1<<15 | funct3<<12 | rd<<7 | opcode)
}

func EncodeR(opcode, rd, funct3, rs1, rs2, funct7 uint32) uint32 {
	return funct7<<25 | rs2<<20 | rs1<<15 | funct3<<12 | rd<<7 | opcode
}

func EncodeS(opcode, funct3, rs1, rs2 uint32, imm int32) uint32 {
	u := uint32(imm) & 0xfff
	return ((u>>5)&0x7f)<<25 | rs2<<20 | rs1<<15 | funct3<<12 | (u&0x1f)<<7 | opcode
}

func EncodeU(opcode, rd, imm20 uint32) uint32 {
	return (imm20&0xfffff)<<12 | rd<<7 | opcode
}

func EncodeEcall() uint32  { return 0x00000073 }
func EncodeEbreak() uint32 { return 0x00100073 }
