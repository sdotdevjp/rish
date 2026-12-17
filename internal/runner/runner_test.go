package runner

import (
	"encoding/binary"
	"strings"
	"testing"
)

// exitELF builds the smallest ET_EXEC RISC-V image whose code is
// the given instruction words, loaded at vaddr 0x10000.
func exitELF(words ...uint32) []byte {
	code := make([]byte, 4*len(words))
	for i, w := range words {
		binary.LittleEndian.PutUint32(code[i*4:], w)
	}
	f := make([]byte, 120+len(code))
	copy(f[0:4], "\x7fELF")
	f[4] = 2                                   // 64-bit
	f[5] = 1                                   // little-endian
	f[6] = 1                                   // version
	binary.LittleEndian.PutUint16(f[16:], 2)   // ET_EXEC
	binary.LittleEndian.PutUint16(f[18:], 243) // EM_RISCV
	binary.LittleEndian.PutUint32(f[20:], 1)   // version
	binary.LittleEndian.PutUint64(f[24:], 0x10000)
	binary.LittleEndian.PutUint64(f[32:], 64)  // phoff
	binary.LittleEndian.PutUint16(f[52:], 64)  // ehsize
	binary.LittleEndian.PutUint16(f[54:], 56)  // phentsize
	binary.LittleEndian.PutUint16(f[56:], 1)   // phnum
	binary.LittleEndian.PutUint32(f[64:], 1)   // PT_LOAD
	binary.LittleEndian.PutUint32(f[68:], 5)   // flags R+X
	binary.LittleEndian.PutUint64(f[72:], 120) // offset
	binary.LittleEndian.PutUint64(f[80:], 0x10000)
	binary.LittleEndian.PutUint64(f[88:], 0x10000)
	binary.LittleEndian.PutUint64(f[96:], uint64(len(code)))
	binary.LittleEndian.PutUint64(f[104:], uint64(len(code)))
	copy(f[120:], code)
	return f
}

func TestRunHello(t *testing.T) {
	out, code, err := RunHello()
	if err != nil {
		t.Fatal(err)
	}
	if out != "Hello, world!\n" {
		t.Errorf("output = %q, want %q", out, "Hello, world!\n")
	}
	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
}

// exit42 is: addi a7, zero, 93 (exit); addi a0, zero, 42; ecall.
var exit42 = []uint32{0x05d00893, 0x02a00513, 0x00000073}

func TestRunELFExitCode(t *testing.T) {
	out, code, err := RunELF(exitELF(exit42...), []string{"prog"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if code != 42 {
		t.Errorf("exit code = %d, want 42", code)
	}
	if out != "" {
		t.Errorf("output = %q, want empty", out)
	}
}

func TestRunELFRejectsBadELF(t *testing.T) {
	if _, _, err := RunELF([]byte("not an elf"), []string{"prog"}, ""); err == nil {
		t.Error("expected an error for a non-ELF program")
	}
}

func TestRunELFRejectsDynamic(t *testing.T) {
	// An ET_DYN image with a PT_INTERP segment must be refused
	// with the interpreter named, not silently misrun.
	f := exitELF(exit42...)
	binary.LittleEndian.PutUint16(f[16:], 3) // ET_DYN
	binary.LittleEndian.PutUint16(f[56:], 2) // phnum = 2
	// Second program header at 64+56=120 would collide with the
	// code; instead point phoff at a fresh table built below.
	_ = f
	dyn := make([]byte, 232)
	copy(dyn, exitELF(exit42...))
	binary.LittleEndian.PutUint16(dyn[16:], 3) // ET_DYN
	binary.LittleEndian.PutUint16(dyn[56:], 2) // phnum
	// phdr 1 (at 120): PT_INTERP, offset 224, 8 bytes "/ld.so\x00"+pad.
	binary.LittleEndian.PutUint32(dyn[120:], 3)
	binary.LittleEndian.PutUint64(dyn[128:], 224)
	binary.LittleEndian.PutUint64(dyn[152:], 8)
	binary.LittleEndian.PutUint64(dyn[160:], 8)
	copy(dyn[224:], "/ld.so\x00\x00")
	_, _, err := RunELF(dyn, []string{"prog"}, "")
	if err == nil || !strings.Contains(err.Error(), "dynamically linked") {
		t.Errorf("err = %v, want a dynamically-linked refusal", err)
	}
}
