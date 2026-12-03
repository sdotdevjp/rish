// Package cpu implements the RV64I base integer instruction set,
// executed one instruction at a time.
//
// Reference: The RISC-V Instruction Set Manual, Volume I: Unprivileged
// ISA, chapters "RV32I Base Integer Instruction Set" and "RV64I Base
// Integer Instruction Set" (the RV64I widening rules). Compressed (RVC)
// decoding is a later milestone; every instruction here is 4 bytes.
package cpu

import (
	"fmt"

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

// CPU holds the hart state: 32 general registers and the program counter.
type CPU struct {
	Regs [32]uint64 // x0 is hardwired to zero: writes to it are discarded.
	PC   uint64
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
	if c.PC%4 != 0 {
		return Continue, fmt.Errorf("misaligned pc=%#x", c.PC)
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
		default:
			return Continue, illegal(c.PC, insn)
		}
		c.SetReg(rd, v)
	case 0x0f: // FENCE / FENCE.I: no-ops in a single-hart interpreter
	case 0x73: // SYSTEM
		switch insn >> 20 {
		case 0:
			result = Ecall
		case 1:
			result = Ebreak
		default:
			return Continue, illegal(c.PC, insn)
		}
	default:
		return Continue, illegal(c.PC, insn)
	}

	c.PC = nextPC
	return result, nil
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
