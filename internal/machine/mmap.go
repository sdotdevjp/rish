package machine

// File-backed and anonymous mmap, munmap and msync, following the
// RISC-V (asm-generic) ABI: mmap=222, munmap=215, msync=227. The
// raw syscall's offset argument is a byte offset (the kernel's
// sys_mmap converts it to pages), and it must be page-aligned.
//
// Mappings live in flat guest memory. Anonymous mappings come from a
// bump arena in the upper half of memory, as before. A file-backed
// mapping is populated at mmap time: the file's bytes from the
// offset are copied in and the rest of the mapping is zero — which
// covers the kernel's rule that the tail of the last page past EOF
// reads as zero. Two deliberate simplifications follow from the flat
// memory model. The kernel raises SIGBUS for an access to a whole
// page past EOF; rish has no fault machinery, so those bytes simply
// read as zero for the whole requested length. And a MAP_SHARED
// mapping is a snapshot too: the guest's writes reach the host file
// when the range is msync'd or munmap'd, not the moment they are
// made, so a read through the descriptor does not observe them
// until then. MAP_PRIVATE mappings are never written back, as on
// Linux.
//
// munmap writes back shared mappings and drops the mapping records
// it fully covers, but it does not reclaim the arena: the bump
// cursor never moves backwards, as before. A mapping record holds a
// reference to its file description, so the host file stays open
// while the mapping exists even if the guest closes the descriptor,
// as on Linux.

const (
	mapShared    = 0x01
	mapPrivate   = 0x02
	mapFixed     = 0x10
	mapAnonymous = 0x20

	protRead  = 0x1
	protWrite = 0x2

	pageMask = 0xfff
)

// fileMapping is one file-backed mapping: the guest range
// [start, start+length) mirrors the host file behind desc starting
// at file offset offset. length is page-rounded, as the kernel's is.
type fileMapping struct {
	start  uint64
	length uint64
	desc   *fileDesc
	offset uint64
	shared bool
}

func (m *Machine) arenaBase() uint64 {
	return (m.Mem.Size() / 2) &^ pageMask
}

// allocMap reserves length (already page-rounded) bytes of guest
// memory for a mapping and returns its start. With MAP_FIXED the
// guest's address is used; otherwise the bump arena hands out a
// fresh range. A fixed mapping inside the arena past the bump
// cursor advances the cursor, so a later allocation cannot be
// handed the same bytes.
func (m *Machine) allocMap(addr, length, flags uint64) (uint64, uint64) {
	if flags&mapFixed != 0 {
		if addr&pageMask != 0 {
			return 0, einval
		}
		end := addr + length
		if end < addr || end > m.Mem.Size() {
			return 0, enomem
		}
		if addr >= m.arenaBase() && end > m.mmapNext {
			m.mmapNext = end
		}
		return addr, 0
	}
	if m.mmapNext == 0 {
		m.mmapNext = m.arenaBase()
	}
	start := m.mmapNext
	end := start + length
	if end > m.Mem.Size() {
		return 0, enomem
	}
	m.mmapNext = end
	return start, 0
}

func (m *Machine) mmap(addr, length, prot, flags, fd, offset uint64) uint64 {
	if length == 0 {
		return einval
	}
	if offset&pageMask != 0 {
		return einval
	}
	if offset+length < offset {
		return einval // offset+length overflows, as the kernel rejects
	}
	rounded := (length + pageMask) &^ pageMask

	var d *fileDesc
	var fileSize uint64
	if flags&mapAnonymous == 0 {
		d = m.desc(fd)
		if d == nil {
			return ebadf
		}
		if d.kind != descFile {
			return enodev
		}
		info, err := d.file.Stat()
		if err != nil {
			return errnoRet(err)
		}
		if !info.Mode().IsRegular() {
			return enodev // directories and devices have no mmap here
		}
		fileSize = uint64(info.Size())
		// The mapping's protection must be compatible with how the
		// descriptor was opened: a shared writable mapping needs a
		// descriptor open for writing, and a readable mapping one
		// open for reading; both are EACCES on Linux.
		if flags&mapShared != 0 && prot&protWrite != 0 && d.acc == 0 {
			return eacces
		}
		if prot&protRead != 0 && d.acc == 1 {
			return eacces
		}
	}

	start, ret := m.allocMap(addr, rounded, flags)
	if ret != 0 {
		return ret
	}
	// The mapping starts zeroed: the arena is fresh, but a
	// MAP_FIXED range can cover bytes a previous mapping left.
	zero := make([]byte, rounded)
	if err := m.Mem.WriteBytes(start, zero); err != nil {
		return enomem
	}
	if d == nil {
		return start
	}
	// Populate from the file: the bytes up to EOF, the rest stays
	// zero (the partial page past EOF, and — the documented
	// simplification — every page past it).
	if offset < fileSize {
		n := fileSize - offset
		if n > length {
			n = length
		}
		buf := make([]byte, n)
		if rn, err := d.file.ReadAt(buf, int64(offset)); err == nil || rn > 0 {
			if err := m.Mem.WriteBytes(start, buf[:rn]); err != nil {
				return enomem
			}
		}
	}
	// A fixed mapping replaces whatever it covers: write back and
	// drop the records it fully covers before recording the new one.
	if flags&mapFixed != 0 {
		m.unmapRange(start, start+rounded, true)
	}
	d.retain()
	m.mappings = append(m.mappings, &fileMapping{
		start:  start,
		length: rounded,
		desc:   d,
		offset: offset,
		shared: flags&mapShared != 0,
	})
	return start
}

// writeBack copies the guest bytes of mp that fall in [lo, hi) to
// the host file, for a MAP_SHARED mapping. The range is clamped to
// the file's current size: bytes at offsets past EOF belong to
// pages the kernel would not write back (an msync there does not
// extend the file), so they are dropped. Errors are ignored: the
// callers (munmap, msync, replacement) have no better answer, and
// the bytes stay in guest memory either way.
func (m *Machine) writeBack(mp *fileMapping, lo, hi uint64) {
	if !mp.shared {
		return
	}
	if lo < mp.start {
		lo = mp.start
	}
	if end := mp.start + mp.length; hi > end {
		hi = end
	}
	if lo >= hi {
		return
	}
	info, err := mp.desc.file.Stat()
	if err != nil {
		return
	}
	if size := uint64(info.Size()); mp.offset+(lo-mp.start) >= size {
		return
	} else if mp.offset+(hi-mp.start) > size {
		hi = mp.start + (size - mp.offset)
	}
	buf := make([]byte, hi-lo)
	if err := m.Mem.ReadBytes(lo, buf); err != nil {
		return
	}
	_, _ = mp.desc.file.WriteAt(buf, int64(mp.offset+(lo-mp.start)))
}

// unmapRange writes back the shared mappings overlapping [lo, hi)
// and, when drop is set, removes and releases the records the range
// fully covers. A partially covered record stays: its covered bytes
// are written back, and a later unmap of the rest still finds it.
func (m *Machine) unmapRange(lo, hi uint64, drop bool) {
	kept := m.mappings[:0]
	for _, mp := range m.mappings {
		m.writeBack(mp, lo, hi)
		if drop && lo <= mp.start && mp.start+mp.length <= hi {
			mp.desc.release()
			continue
		}
		kept = append(kept, mp)
	}
	if drop {
		m.mappings = kept
	}
}

func (m *Machine) munmap(addr, length uint64) uint64 {
	if addr&pageMask != 0 || length == 0 {
		return einval
	}
	rounded := (length + pageMask) &^ pageMask
	m.unmapRange(addr, addr+rounded, true)
	return 0
}

// msync flushes the shared mappings overlapping the range to their
// host files. The range must start page-aligned and cover at least
// one mapping, as on Linux; the flags (MS_SYNC / MS_ASYNC /
// MS_INVALIDATE) do not change what a synchronous copy does.
func (m *Machine) msync(addr, length, flags uint64) uint64 {
	if addr&pageMask != 0 {
		return einval
	}
	rounded := (length + pageMask) &^ pageMask
	found := false
	for _, mp := range m.mappings {
		if mp.start < addr+rounded && addr < mp.start+mp.length {
			found = true
			m.writeBack(mp, addr, addr+rounded)
		}
	}
	if !found {
		return enomem
	}
	return 0
}

// dropMappings writes back and releases every mapping record. It is
// what execve does to the old image's mappings (the descriptor table
// itself survives execve).
func (m *Machine) dropMappings() {
	for _, mp := range m.mappings {
		m.writeBack(mp, mp.start, mp.start+mp.length)
		mp.desc.release()
	}
	m.mappings = nil
}

// releaseMappingsExcept writes back and releases every mapping
// record that is not in keep, then restores the record list to keep.
// clone's restore uses it on the child's records: the mappings the
// child created go away, the parent's records come back untouched.
func (m *Machine) releaseMappingsExcept(keep []*fileMapping) {
	kept := make(map[*fileMapping]bool, len(keep))
	for _, mp := range keep {
		kept[mp] = true
	}
	for _, mp := range m.mappings {
		if kept[mp] {
			continue
		}
		m.writeBack(mp, mp.start, mp.start+mp.length)
		mp.desc.release()
	}
	m.mappings = keep
}
