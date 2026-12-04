package elf

import (
	"encoding/binary"
	"strings"
	"testing"

	"github.com/sdotdevjp/rish/internal/memory"
)

// syntheticELF builds the smallest possible valid RV64 ET_EXEC image by
// hand: one PT_LOAD at vaddr 0x1000 containing 4 bytes of code.
func syntheticELF() []byte {
	f := make([]byte, 64+56+4)
	copy(f[0:4], "\x7fELF")
	f[4] = 2                                       // 64-bit
	f[5] = 1                                       // little-endian
	f[6] = 1                                       // version
	binary.LittleEndian.PutUint16(f[16:], 2)       // ET_EXEC
	binary.LittleEndian.PutUint16(f[18:], EMRISCV) // e_machine
	binary.LittleEndian.PutUint32(f[20:], 1)       // version
	binary.LittleEndian.PutUint64(f[24:], 0x1000)  // entry
	binary.LittleEndian.PutUint64(f[32:], 64)      // phoff
	binary.LittleEndian.PutUint16(f[52:], 64)      // ehsize
	binary.LittleEndian.PutUint16(f[54:], 56)      // phentsize
	binary.LittleEndian.PutUint16(f[56:], 1)       // phnum
	binary.LittleEndian.PutUint32(f[64:], 1)       // PT_LOAD
	binary.LittleEndian.PutUint32(f[68:], 5)       // flags R+X
	binary.LittleEndian.PutUint64(f[72:], 120)     // offset
	binary.LittleEndian.PutUint64(f[80:], 0x1000)  // vaddr
	binary.LittleEndian.PutUint64(f[88:], 0x1000)  // paddr
	binary.LittleEndian.PutUint64(f[96:], 4)       // filesz
	binary.LittleEndian.PutUint64(f[104:], 4)      // memsz
	copy(f[120:], []byte{0x13, 0x05, 0x00, 0x00})  // addi a0, zero, 0
	return f
}

func TestLoadsASyntheticRISCVELF(t *testing.T) {
	mem := memory.New(0x10000)
	info, err := Load(mem, syntheticELF())
	if err != nil {
		t.Fatal(err)
	}
	if info.Entry != 0x1000 {
		t.Errorf("entry = %#x, want 0x1000", info.Entry)
	}
	if info.Brk != 0x2000 {
		t.Errorf("brk = %#x, want 0x2000 (page-rounded end of image)", info.Brk)
	}
	if info.Phdr != 0 {
		t.Errorf("phdr = %#x, want 0 (headers are outside the segment)", info.Phdr)
	}
	v, err := mem.ReadUint32(0x1000)
	if err != nil {
		t.Fatal(err)
	}
	if v != 0x00000513 {
		t.Errorf("word at entry = %#x, want 0x513", v)
	}
}

// syntheticDynELF builds a minimal ET_DYN image with a PT_INTERP
// segment: the interpreter path at file offset 176 and a 4-byte
// PT_LOAD at vaddr 0.
func syntheticDynELF() []byte {
	f := make([]byte, 204)
	copy(f[0:4], "\x7fELF")
	f[4] = 2                                       // 64-bit
	f[5] = 1                                       // little-endian
	f[6] = 1                                       // version
	binary.LittleEndian.PutUint16(f[16:], 3)       // ET_DYN
	binary.LittleEndian.PutUint16(f[18:], EMRISCV) // e_machine
	binary.LittleEndian.PutUint32(f[20:], 1)       // version
	binary.LittleEndian.PutUint64(f[24:], 0)       // entry (vaddr 0)
	binary.LittleEndian.PutUint64(f[32:], 64)      // phoff
	binary.LittleEndian.PutUint16(f[52:], 64)      // ehsize
	binary.LittleEndian.PutUint16(f[54:], 56)      // phentsize
	binary.LittleEndian.PutUint16(f[56:], 2)       // phnum
	// Program header 0: PT_INTERP at offset 176, 11 bytes.
	binary.LittleEndian.PutUint32(f[64:], 3)   // PT_INTERP
	binary.LittleEndian.PutUint64(f[72:], 176) // offset
	binary.LittleEndian.PutUint64(f[96:], 11)  // filesz
	binary.LittleEndian.PutUint64(f[104:], 11) // memsz
	copy(f[176:], "/lib/ld.so\x00")            // interp path
	// Program header 1: PT_LOAD, 4 bytes of code at vaddr 0.
	binary.LittleEndian.PutUint32(f[120:], 1)     // PT_LOAD
	binary.LittleEndian.PutUint32(f[124:], 5)     // flags R+X
	binary.LittleEndian.PutUint64(f[128:], 200)   // offset
	binary.LittleEndian.PutUint64(f[136:], 0)     // vaddr
	binary.LittleEndian.PutUint64(f[144:], 0)     // paddr
	binary.LittleEndian.PutUint64(f[152:], 4)     // filesz
	binary.LittleEndian.PutUint64(f[160:], 4)     // memsz
	copy(f[200:], []byte{0x13, 0x05, 0x00, 0x00}) // addi a0, zero, 0
	return f
}

func TestLoadAtAppliesBiasAndReportsInterp(t *testing.T) {
	mem := memory.New(0x100000)
	info, err := LoadAt(mem, syntheticDynELF(), 0x40000)
	if err != nil {
		t.Fatal(err)
	}
	if info.Interp != "/lib/ld.so" {
		t.Errorf("interp = %q, want %q", info.Interp, "/lib/ld.so")
	}
	if info.Base != 0x40000 {
		t.Errorf("base = %#x, want 0x40000", info.Base)
	}
	if info.Entry != 0x40000 {
		t.Errorf("entry = %#x, want 0x40000 (bias + vaddr 0)", info.Entry)
	}
	if info.Brk != 0x41000 {
		t.Errorf("brk = %#x, want 0x41000", info.Brk)
	}
	v, err := mem.ReadUint32(0x40000)
	if err != nil {
		t.Fatal(err)
	}
	if v != 0x00000513 {
		t.Errorf("word at biased entry = %#x, want 0x513", v)
	}
}

func TestRejectsWrongMachine(t *testing.T) {
	f := syntheticELF()
	binary.LittleEndian.PutUint16(f[18:], 62) // EM_X86_64
	mem := memory.New(0x10000)
	_, err := Load(mem, f)
	if err == nil || !strings.Contains(err.Error(), "e_machine=62") {
		t.Errorf("err = %v, want e_machine=62 error", err)
	}
}
