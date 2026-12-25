package machine

import (
	"os"
	"path/filepath"
	"testing"
)

// mmapForTest drives handleSyscall for mmap with all six arguments.
func (m *Machine) mmapForTest(addr, length, prot, flags, fd, offset uint64) uint64 {
	m.CPU.SetReg(17, SysMmap)
	m.CPU.SetReg(10, addr)
	m.CPU.SetReg(11, length)
	m.CPU.SetReg(12, prot)
	m.CPU.SetReg(13, flags)
	m.CPU.SetReg(14, fd)
	m.CPU.SetReg(15, offset)
	m.handleSyscall()
	return m.CPU.Reg(10)
}

func openForTest(t *testing.T, m *Machine, path string, flags uint64) uint64 {
	t.Helper()
	putPath(t, m, path)
	fd := m.syscallForTest(SysOpenat, atFDCWD, pathAddr, flags, 0)
	if int64(fd) < 0 {
		t.Fatalf("openat(%s) = %d", path, int64(fd))
	}
	return fd
}

func TestMmapFileBackedPrivate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data.bin")
	content := []byte("0123456789abcdef")
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(0x10000, CodeAddr)
	fd := openForTest(t, m, path, 0) // O_RDONLY

	base := m.mmapForTest(0, 8192, protRead, mapPrivate, fd, 0)
	if int64(base) < 0 {
		t.Fatalf("mmap = %d", int64(base))
	}
	got := make([]byte, len(content))
	if err := m.Mem.ReadBytes(base, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != string(content) {
		t.Errorf("mapped bytes = %q, want %q", got, content)
	}
	// The rest of the last page past EOF, and the whole page after
	// it, read as zero (the kernel zeroes the partial page; pages
	// wholly past EOF would SIGBUS there, and read as zero here).
	tail := make([]byte, 8192-len(content))
	if err := m.Mem.ReadBytes(base+uint64(len(content)), tail); err != nil {
		t.Fatal(err)
	}
	for i, b := range tail {
		if b != 0 {
			t.Fatalf("byte past EOF at +%d = %d, want 0", i, b)
		}
	}
	// A private mapping's writes never reach the file, even at
	// munmap.
	if err := m.Mem.WriteBytes(base, []byte("XX")); err != nil {
		t.Fatal(err)
	}
	if ret := m.munmap(base, 8192); ret != 0 {
		t.Fatalf("munmap = %d", int64(ret))
	}
	back, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(back) != string(content) {
		t.Errorf("file after private munmap = %q, want %q", back, content)
	}
}

func TestMmapFileBackedOffset(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.bin")
	content := make([]byte, 8192)
	for i := range content {
		content[i] = byte(i / 4096)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(0x10000, CodeAddr)
	fd := openForTest(t, m, path, 0)
	base := m.mmapForTest(0, 4096, protRead, mapPrivate, fd, 4096)
	if int64(base) < 0 {
		t.Fatalf("mmap = %d", int64(base))
	}
	b, err := m.Mem.ReadUint8(base)
	if err != nil {
		t.Fatal(err)
	}
	if b != 1 {
		t.Errorf("first byte at offset 4096 = %d, want 1", b)
	}
}

func TestMmapSharedWriteBackOnMsyncAndMunmap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shared.bin")
	if err := os.WriteFile(path, []byte("hello....."), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(0x10000, CodeAddr)
	fd := openForTest(t, m, path, 2) // O_RDWR

	base := m.mmapForTest(0, 4096, protRead|protWrite, mapShared, fd, 0)
	if int64(base) < 0 {
		t.Fatalf("mmap = %d", int64(base))
	}
	if err := m.Mem.WriteBytes(base, []byte("HELLO")); err != nil {
		t.Fatal(err)
	}
	// Not yet written back: the snapshot reaches the file at msync.
	if back, _ := os.ReadFile(path); string(back) != "hello....." {
		t.Fatalf("file before msync = %q, want the original", back)
	}
	m.CPU.SetReg(17, SysMsync)
	m.CPU.SetReg(10, base)
	m.CPU.SetReg(11, 4096)
	m.CPU.SetReg(12, 4) // MS_SYNC
	m.handleSyscall()
	if ret := m.CPU.Reg(10); ret != 0 {
		t.Fatalf("msync = %d", int64(ret))
	}
	if back, _ := os.ReadFile(path); string(back) != "HELLO....." {
		t.Fatalf("file after msync = %q, want HELLO.....", back)
	}
	// And again at munmap, after closing the descriptor first: the
	// mapping keeps the description alive, as on Linux.
	if err := m.Mem.WriteBytes(base, []byte("bye")); err != nil {
		t.Fatal(err)
	}
	if ret := m.syscallForTest(SysClose, fd, 0, 0, 0); ret != 0 {
		t.Fatalf("close = %d", int64(ret))
	}
	if ret := m.munmap(base, 4096); ret != 0 {
		t.Fatalf("munmap = %d", int64(ret))
	}
	if back, _ := os.ReadFile(path); string(back) != "byeLO....." {
		t.Errorf("file after munmap = %q, want byeLO.....", back)
	}
}

func TestMmapErrors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data.bin")
	if err := os.WriteFile(path, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(0x10000, CodeAddr)
	rdonly := openForTest(t, m, path, 0)
	wronly := openForTest(t, m, path, 1)

	cases := []struct {
		name string
		ret  uint64
		want uint64
	}{
		{"zero length", m.mmapForTest(0, 0, protRead, mapPrivate, rdonly, 0), einval},
		{"unaligned offset", m.mmapForTest(0, 4096, protRead, mapPrivate, rdonly, 1), einval},
		{"bad fd", m.mmapForTest(0, 4096, protRead, mapPrivate, 99, 0), ebadf},
		{"stdin has no mmap", m.mmapForTest(0, 4096, protRead, mapPrivate, 0, 0), enodev},
		{"shared write on O_RDONLY", m.mmapForTest(0, 4096, protRead|protWrite, mapShared, rdonly, 0), eacces},
		{"read on O_WRONLY", m.mmapForTest(0, 4096, protRead, mapPrivate, wronly, 0), eacces},
	}
	for _, c := range cases {
		if c.ret != c.want {
			t.Errorf("%s: mmap = %d, want %d", c.name, int64(c.ret), int64(c.want))
		}
	}
	// A directory descriptor cannot be mapped.
	dfd := openForTest(t, m, dir, 0)
	if ret := m.mmapForTest(0, 4096, protRead, mapPrivate, dfd, 0); ret != enodev {
		t.Errorf("mmap of directory = %d, want ENODEV", int64(ret))
	}
	// Anonymous mmap still works, and munmap/msync validate.
	base := m.mmapForTest(0, 4096, protRead|protWrite, mapPrivate|mapAnonymous, ^uint64(0), 0)
	if int64(base) < 0 {
		t.Fatalf("anonymous mmap = %d", int64(base))
	}
	if ret := m.munmap(base+1, 4096); ret != einval {
		t.Errorf("munmap unaligned = %d, want EINVAL", int64(ret))
	}
	if ret := m.msync(base, 4096, 0); ret != enomem {
		t.Errorf("msync of unmapped = %d, want ENOMEM", int64(ret))
	}
}

// preadForTest drives handleSyscall for pread64/pwrite64 with the
// split offset in a3/a4.
func (m *Machine) preadForTest(n, fd, buf, count, pos uint64) uint64 {
	m.CPU.SetReg(17, n)
	m.CPU.SetReg(10, fd)
	m.CPU.SetReg(11, buf)
	m.CPU.SetReg(12, count)
	m.CPU.SetReg(13, pos)
	m.CPU.SetReg(14, 0)
	m.handleSyscall()
	return m.CPU.Reg(10)
}

func TestPreadPwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pos.bin")
	if err := os.WriteFile(path, []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(0x10000, CodeAddr)
	fd := openForTest(t, m, path, 2) // O_RDWR

	n := m.preadForTest(SysPread64, fd, bufAddr, 4, 6)
	if n != 4 {
		t.Fatalf("pread = %d, want 4", n)
	}
	got := make([]byte, 4)
	if err := m.Mem.ReadBytes(bufAddr, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != "6789" {
		t.Errorf("pread bytes = %q, want 6789", got)
	}
	// The descriptor position did not move: a plain read still
	// starts at offset 0.
	if n := m.syscallForTest(SysRead, fd, bufAddr, 2, 0); n != 2 {
		t.Fatalf("read after pread = %d, want 2", n)
	}
	// pwrite at offset 2, then verify on the host.
	if err := m.Mem.WriteBytes(bufAddr, []byte("XY")); err != nil {
		t.Fatal(err)
	}
	if n := m.preadForTest(SysPwrite64, fd, bufAddr, 2, 2); n != 2 {
		t.Fatalf("pwrite = %d, want 2", n)
	}
	if back, _ := os.ReadFile(path); string(back) != "01XY456789" {
		t.Errorf("file after pwrite = %q, want 01XY456789", back)
	}
	// pread at EOF is 0; on stdin it is ESPIPE; a negative offset
	// is EINVAL.
	if n := m.preadForTest(SysPread64, fd, bufAddr, 4, 100); n != 0 {
		t.Errorf("pread at EOF = %d, want 0", n)
	}
	if ret := m.preadForTest(SysPread64, 0, bufAddr, 4, 0); ret != espipe {
		t.Errorf("pread on stdin = %d, want ESPIPE", int64(ret))
	}
	m.CPU.SetReg(14, ^uint64(0)) // offset -1
	m.CPU.SetReg(17, SysPread64)
	m.CPU.SetReg(10, fd)
	m.CPU.SetReg(11, bufAddr)
	m.CPU.SetReg(12, 4)
	m.CPU.SetReg(13, ^uint64(0))
	m.handleSyscall()
	if ret := m.CPU.Reg(10); ret != einval {
		t.Errorf("pread offset -1 = %d, want EINVAL", int64(ret))
	}
}

func TestMmapFixedReplaces(t *testing.T) {
	dir := t.TempDir()
	p1 := filepath.Join(dir, "one.bin")
	p2 := filepath.Join(dir, "two.bin")
	if err := os.WriteFile(p1, []byte("1111"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p2, []byte("2222"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(0x10000, CodeAddr)
	fd1 := openForTest(t, m, p1, 0)
	fd2 := openForTest(t, m, p2, 0)

	base := m.mmapForTest(0, 4096, protRead, mapPrivate, fd1, 0)
	if int64(base) < 0 {
		t.Fatalf("mmap = %d", int64(base))
	}
	again := m.mmapForTest(base, 4096, protRead, mapPrivate|mapFixed, fd2, 0)
	if again != base {
		t.Fatalf("MAP_FIXED mmap = %#x, want %#x", again, base)
	}
	got := make([]byte, 4)
	if err := m.Mem.ReadBytes(base, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != "2222" {
		t.Errorf("bytes after MAP_FIXED = %q, want 2222", got)
	}
	if len(m.mappings) != 1 {
		t.Errorf("mappings = %d, want 1 (the replaced record is gone)", len(m.mappings))
	}
	// An unaligned fixed address is EINVAL.
	if ret := m.mmapForTest(base+1, 4096, protRead, mapPrivate|mapFixed, fd2, 0); ret != einval {
		t.Errorf("MAP_FIXED unaligned = %d, want EINVAL", int64(ret))
	}
}

func TestMunmapReclaimsArena(t *testing.T) {
	m := New(0x10000, CodeAddr)
	anon := func(length uint64) uint64 {
		base := m.mmapForTest(0, length, protRead|protWrite, mapPrivate|mapAnonymous, ^uint64(0), 0)
		if int64(base) < 0 {
			t.Fatalf("anonymous mmap(%d) = %d", length, int64(base))
		}
		return base
	}
	a := anon(8192)
	b := anon(4096)
	if b != a+8192 {
		t.Fatalf("second mmap = %#x, want %#x (bump after the first)", b, a+8192)
	}
	if ret := m.munmap(a, 8192); ret != 0 {
		t.Fatalf("munmap = %d", int64(ret))
	}
	// The freed range is reused before the bump cursor advances,
	// split from its low end.
	if c := anon(4096); c != a {
		t.Errorf("mmap after munmap = %#x, want %#x (the freed range)", c, a)
	}
	if d := anon(4096); d != a+4096 {
		t.Errorf("mmap = %#x, want %#x (the rest of the freed range)", d, a+4096)
	}
	// The free list is empty again: the next mapping comes from
	// the bump cursor, past b.
	if e := anon(4096); e != b+4096 {
		t.Errorf("mmap = %#x, want %#x (bump cursor)", e, b+4096)
	}
	// A request too big for any free range does not split one:
	// free a middle range, then ask for more than it holds.
	if ret := m.munmap(b, 4096); ret != 0 {
		t.Fatalf("munmap = %d", int64(ret))
	}
	if f := anon(8192); f != b+8192 {
		t.Errorf("oversized mmap = %#x, want %#x (bump, free range untouched)", f, b+8192)
	}
	if g := anon(4096); g != b {
		t.Errorf("mmap = %#x, want %#x (the free range, still intact)", g, b)
	}
}

func TestMunmapCoalescesFreeRanges(t *testing.T) {
	m := New(0x10000, CodeAddr)
	anon := func(length uint64) uint64 {
		base := m.mmapForTest(0, length, protRead|protWrite, mapPrivate|mapAnonymous, ^uint64(0), 0)
		if int64(base) < 0 {
			t.Fatalf("anonymous mmap(%d) = %d", length, int64(base))
		}
		return base
	}
	a := anon(4096)
	b := anon(4096)
	if ret := m.munmap(a, 4096); ret != 0 {
		t.Fatalf("munmap = %d", int64(ret))
	}
	if ret := m.munmap(b, 4096); ret != 0 {
		t.Fatalf("munmap = %d", int64(ret))
	}
	if len(m.mmapFree) != 1 {
		t.Fatalf("free list = %v, want one coalesced range", m.mmapFree)
	}
	// The coalesced range serves a mapping as large as both
	// originals together.
	if c := anon(8192); c != a {
		t.Errorf("mmap = %#x, want %#x (the coalesced range)", c, a)
	}
}

func TestMunmapPartialFileMappingNotReused(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data.bin")
	if err := os.WriteFile(path, []byte("0123456789abcdef"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(0x10000, CodeAddr)
	fd := openForTest(t, m, path, 0)

	base := m.mmapForTest(0, 8192, protRead, mapPrivate, fd, 0)
	if int64(base) < 0 {
		t.Fatalf("mmap = %d", int64(base))
	}
	// Unmapping half leaves the mapping record in place, so that
	// half must not be handed out again.
	if ret := m.munmap(base, 4096); ret != 0 {
		t.Fatalf("munmap = %d", int64(ret))
	}
	other := m.mmapForTest(0, 4096, protRead|protWrite, mapPrivate|mapAnonymous, ^uint64(0), 0)
	if other == base {
		t.Errorf("anonymous mmap reused %#x, which a surviving file mapping still covers", base)
	}
	// A whole-range munmap drops the record, and then the range
	// is reusable.
	if ret := m.munmap(base, 8192); ret != 0 {
		t.Fatalf("munmap = %d", int64(ret))
	}
	if len(m.mappings) != 0 {
		t.Fatalf("mappings = %d, want 0", len(m.mappings))
	}
	again := m.mmapForTest(0, 4096, protRead|protWrite, mapPrivate|mapAnonymous, ^uint64(0), 0)
	if again != base {
		t.Errorf("anonymous mmap = %#x, want %#x (the fully freed range)", again, base)
	}
}

func TestMmapFixedOccupiesFreeRange(t *testing.T) {
	m := New(0x10000, CodeAddr)
	anon := func(addr, length, flags uint64) uint64 {
		base := m.mmapForTest(addr, length, protRead|protWrite, flags, ^uint64(0), 0)
		if int64(base) < 0 {
			t.Fatalf("mmap = %d", int64(base))
		}
		return base
	}
	a := anon(0, 8192, mapPrivate|mapAnonymous)
	if ret := m.munmap(a, 8192); ret != 0 {
		t.Fatalf("munmap = %d", int64(ret))
	}
	// A fixed mapping placed in the middle of the free range
	// splits it: the parts on either side stay reusable, the
	// middle does not come back.
	mid := anon(a+4096, 4096, mapPrivate|mapAnonymous|mapFixed)
	if mid != a+4096 {
		t.Fatalf("MAP_FIXED mmap = %#x, want %#x", mid, a+4096)
	}
	if got := anon(0, 4096, mapPrivate|mapAnonymous); got != a {
		t.Errorf("mmap = %#x, want %#x (the free part before the fixed mapping)", got, a)
	}
	if got := anon(0, 4096, mapPrivate|mapAnonymous); got == mid {
		t.Errorf("mmap reused the fixed mapping at %#x", mid)
	}
}
