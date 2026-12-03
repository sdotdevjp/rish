package machine

import "github.com/sdotdevjp/rish/internal/cpu"

// The built-in guest program. It performs a raw write ecall and an
// exit ecall, with no libc involved.
//
// Layout: code at CodeAddr, the message at MsgAddr.
const (
	CodeAddr = 0x1000
	MsgAddr  = 0x2000
)

var Msg = []byte("Hello, world!\n")

// HelloProgram returns the instruction words of the built-in guest.
// Register numbers: a0=10, a1=11, a2=12, a7=17.
func HelloProgram() []uint32 {
	return []uint32{
		cpu.EncodeI(0x13, 17, 0, 0, SysWrite),        // addi a7, zero, 64 (write)
		cpu.EncodeI(0x13, 10, 0, 0, 1),               // addi a0, zero, 1 (stdout)
		cpu.EncodeU(0x37, 11, 2),                     // lui a1, 2 (0x2000)
		cpu.EncodeI(0x13, 12, 0, 0, int32(len(Msg))), // addi a2, zero, 14
		cpu.EncodeEcall(),                            // ecall
		cpu.EncodeI(0x13, 17, 0, 0, SysExit),         // addi a7, zero, 93 (exit)
		cpu.EncodeI(0x13, 10, 0, 0, 0),               // addi a0, zero, 0
		cpu.EncodeEcall(),                            // ecall
	}
}

// LoadHello installs the built-in guest program and its message.
func LoadHello(m *Machine) error {
	for i, w := range HelloProgram() {
		if err := m.Mem.WriteUint32(CodeAddr+uint64(i*4), w); err != nil {
			return err
		}
	}
	return m.Mem.WriteBytes(MsgAddr, Msg)
}
