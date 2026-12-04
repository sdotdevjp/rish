// Package elf implements a minimal ELF64 loader for little-endian
// RISC-V executables.
//
// It handles ET_EXEC and ET_DYN images with PT_LOAD segments. For a
// dynamically linked image the PT_INTERP path is reported in the
// returned Info; loading the interpreter itself, at its own bias, is
// the caller's job (see LoadAt).
package elf

import (
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/sdotdevjp/rish/internal/memory"
)

const EMRISCV = 243

const (
	ptLoad   = 1
	ptInterp = 3
)

const (
	etExec = 2
	etDyn  = 3
)

// Info describes a loaded image: what the machine needs to start it
// the way the Linux kernel would.
type Info struct {
	// Entry is the image's entry point, with the load bias applied
	// for ET_DYN images.
	Entry uint64
	// Base is the load bias the image was loaded at (0 for ET_EXEC).
	Base uint64
	// Brk is the initial program break: the end of the loaded image,
	// rounded up to a page boundary.
	Brk uint64
	// Phdr is the guest address of the program header table (0 if the
	// headers are not part of any loaded segment), for AT_PHDR.
	Phdr  uint64
	Phnum uint64
	// Interp is the PT_INTERP interpreter path, or "" for a static
	// image.
	Interp string
}

// Load copies the PT_LOAD segments of the ELF image in bytes into
// guest memory at their virtual addresses. It is LoadAt with a zero
// load bias, suitable for ET_EXEC images.
func Load(mem *memory.Memory, bytes []byte) (*Info, error) {
	return LoadAt(mem, bytes, 0)
}

// LoadAt is Load with an explicit load bias: for an ET_DYN image every
// virtual address (segments, entry, program headers) is relocated by
// bias, the way the kernel maps a position-independent executable or
// a shared object. The bias is ignored for ET_EXEC images, whose
// addresses are absolute.
func LoadAt(mem *memory.Memory, bytes []byte, bias uint64) (*Info, error) {
	if len(bytes) < 64 {
		return nil, errors.New("file too small for an ELF64 header")
	}
	if string(bytes[0:4]) != "\x7fELF" {
		return nil, errors.New("bad ELF magic")
	}
	if bytes[4] != 2 {
		return nil, errors.New("not a 64-bit ELF")
	}
	if bytes[5] != 1 {
		return nil, errors.New("not a little-endian ELF")
	}
	u16 := func(off int) uint16 { return binary.LittleEndian.Uint16(bytes[off:]) }
	u32 := func(off int) uint32 { return binary.LittleEndian.Uint32(bytes[off:]) }
	u64 := func(off int) uint64 { return binary.LittleEndian.Uint64(bytes[off:]) }

	eType := u16(16)
	if eType != etExec && eType != etDyn {
		return nil, fmt.Errorf("unsupported e_type=%d", eType)
	}
	if m := u16(18); m != EMRISCV {
		return nil, fmt.Errorf("e_machine=%d, expected EM_RISCV (243)", m)
	}
	if eType == etExec {
		bias = 0
	}
	entry := u64(24) + bias
	phoff := u64(32)
	phentsize := int(u16(54))
	phnum := int(u16(56))
	info := &Info{Entry: entry, Base: bias, Phnum: uint64(phnum)}

	for i := 0; i < phnum; i++ {
		off := int(phoff) + i*phentsize
		if off+56 > len(bytes) {
			return nil, errors.New("truncated program header")
		}
		pType := u32(off)
		pOffset := int(u64(off + 8))
		pVaddr := u64(off+16) + bias
		pFilesz := int(u64(off + 32))
		pMemsz := u64(off + 40)
		switch pType {
		case ptLoad:
			if pVaddr+pMemsz < pVaddr || pVaddr+pMemsz > mem.Size() {
				return nil, fmt.Errorf("PT_LOAD segment at %#x (%d bytes) does not fit in guest memory", pVaddr, pMemsz)
			}
			if pOffset+pFilesz < pOffset || pOffset+pFilesz > len(bytes) {
				return nil, errors.New("truncated segment")
			}
			if err := mem.WriteBytes(pVaddr, bytes[pOffset:pOffset+pFilesz]); err != nil {
				return nil, err
			}
			// Zero the bss tail (memsz > filesz) explicitly: a later
			// segment may have overlapped it.
			if pMemsz > uint64(pFilesz) {
				zeros := make([]byte, pMemsz-uint64(pFilesz))
				if err := mem.WriteBytes(pVaddr+uint64(pFilesz), zeros); err != nil {
					return nil, err
				}
			}
			if end := pVaddr + pMemsz; end > info.Brk {
				info.Brk = end
			}
			// If this segment contains the program header table, the
			// headers are mapped at AT_PHDR's address.
			if uint64(pOffset) <= phoff && phoff < uint64(pOffset)+uint64(pFilesz) {
				info.Phdr = pVaddr + (phoff - uint64(pOffset))
			}
		case ptInterp:
			if pOffset+pFilesz < pOffset || pOffset+pFilesz > len(bytes) {
				return nil, errors.New("truncated interp")
			}
			raw := bytes[pOffset : pOffset+pFilesz]
			for len(raw) > 0 && raw[len(raw)-1] == 0 {
				raw = raw[:len(raw)-1]
			}
			info.Interp = string(raw)
		}
	}
	info.Brk = (info.Brk + 0xfff) &^ 0xfff // page-rounded, like the kernel
	return info, nil
}
