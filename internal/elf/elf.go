// Package elf implements a minimal ELF64 loader for little-endian
// RISC-V executables.
//
// It handles ET_EXEC and ET_DYN images with PT_LOAD segments. PT_INTERP
// (dynamic linking) is recognised and reported, not yet followed:
// static binaries first, dynamic linking later.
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

// InterpError reports a dynamically linked ELF; the interpreter path is
// in Path. Dynamic linking is a later milestone.
type InterpError struct{ Path string }

func (e *InterpError) Error() string {
	return fmt.Sprintf("dynamically linked ELF (PT_INTERP=%s) is not supported yet", e.Path)
}

// Info describes a loaded image: what the machine needs to start it
// the way the Linux kernel would.
type Info struct {
	Entry uint64
	// Brk is the initial program break: the end of the loaded image,
	// rounded up to a page boundary.
	Brk uint64
	// Phdr is the guest address of the program header table (0 if the
	// headers are not part of any loaded segment), for AT_PHDR.
	Phdr  uint64
	Phnum uint64
}

// Load copies the PT_LOAD segments of the ELF image in bytes into guest
// memory and returns information about the loaded image.
func Load(mem *memory.Memory, bytes []byte) (*Info, error) {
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
	if eType != 2 && eType != 3 {
		return nil, fmt.Errorf("unsupported e_type=%d", eType)
	}
	if m := u16(18); m != EMRISCV {
		return nil, fmt.Errorf("e_machine=%d, expected EM_RISCV (243)", m)
	}
	entry := u64(24)
	phoff := u64(32)
	phentsize := int(u16(54))
	phnum := int(u16(56))
	info := &Info{Entry: entry, Phnum: uint64(phnum)}

	for i := 0; i < phnum; i++ {
		off := int(phoff) + i*phentsize
		if off+56 > len(bytes) {
			return nil, errors.New("truncated program header")
		}
		pType := u32(off)
		pOffset := int(u64(off + 8))
		pVaddr := u64(off + 16)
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
			return nil, &InterpError{Path: string(raw)}
		}
	}
	info.Brk = (info.Brk + 0xfff) &^ 0xfff // page-rounded, like the kernel
	return info, nil
}
