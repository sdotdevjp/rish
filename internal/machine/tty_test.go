package machine

import (
	"encoding/binary"
	"testing"
)

const ttyAddr = 0x3000

func TestIoctlNoTerminalByDefault(t *testing.T) {
	m := New(0x10000, CodeAddr)
	// Without the opt-in there is no terminal: every terminal
	// request on an open standard descriptor is ENOTTY (which is
	// what makes musl's isatty answer 0), and a bad descriptor
	// is EBADF.
	for _, req := range []uint64{ioctlTCGETS, ioctlTCSETS, ioctlTIOCGWINSZ, ioctlTIOCSWINSZ} {
		if got := m.ioctl(1, req, ttyAddr); got != enotty {
			t.Errorf("ioctl(1, %#x) = %#x, want ENOTTY (%#x)", req, got, enotty)
		}
	}
	if got := m.ioctl(99, ioctlTCGETS, ttyAddr); got != ebadf {
		t.Errorf("ioctl(99, TCGETS) = %#x, want EBADF (%#x)", got, ebadf)
	}
}

func TestIoctlTerminalDefaults(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.Terminal = true
	if got := m.ioctl(0, ioctlTCGETS, ttyAddr); got != 0 {
		t.Fatalf("TCGETS = %#x, want 0", got)
	}
	buf := make([]byte, 36)
	if err := m.Mem.ReadBytes(ttyAddr, buf); err != nil {
		t.Fatal(err)
	}
	if got := binary.LittleEndian.Uint32(buf[0:]); got != ttyICRNL|ttyIXON {
		t.Errorf("c_iflag = %#x, want ICRNL|IXON", got)
	}
	if got := binary.LittleEndian.Uint32(buf[8:]); got != ttyB38400|ttyCS8|ttyCREAD|ttyHUPCL {
		t.Errorf("c_cflag = %#x, want B38400|CS8|CREAD|HUPCL", got)
	}
	lflag := binary.LittleEndian.Uint32(buf[12:])
	if lflag&ttyICANON == 0 || lflag&ttyECHO == 0 || lflag&ttyISIG == 0 {
		t.Errorf("c_lflag = %#x, want ICANON, ECHO and ISIG set", lflag)
	}
	if buf[16] != 0 {
		t.Errorf("c_line = %d, want 0 (N_TTY)", buf[16])
	}
	if buf[17+4] != 4 { // VEOF is ^D
		t.Errorf("c_cc[VEOF] = %d, want 4", buf[17+4])
	}
	if buf[17+6] != 1 { // VMIN
		t.Errorf("c_cc[VMIN] = %d, want 1", buf[17+6])
	}

	// The window size is 80x24, readable on any standard fd.
	if got := m.ioctl(1, ioctlTIOCGWINSZ, ttyAddr); got != 0 {
		t.Fatalf("TIOCGWINSZ = %#x, want 0", got)
	}
	rows, err := m.Mem.ReadUint16(ttyAddr)
	if err != nil {
		t.Fatal(err)
	}
	cols, err := m.Mem.ReadUint16(ttyAddr + 2)
	if err != nil {
		t.Fatal(err)
	}
	if rows != 24 || cols != 80 {
		t.Errorf("winsize = %dx%d, want 80x24", cols, rows)
	}
}

func TestIoctlTerminalSetAndReadBack(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.Terminal = true
	// Clear ICANON and ECHO (a raw-mode guest) and set a new
	// window size on fd 0; both read back on fd 2, because the
	// standard descriptors are one shared terminal.
	if got := m.ioctl(0, ioctlTCGETS, ttyAddr); got != 0 {
		t.Fatalf("TCGETS = %#x, want 0", got)
	}
	buf := make([]byte, 36)
	if err := m.Mem.ReadBytes(ttyAddr, buf); err != nil {
		t.Fatal(err)
	}
	lflag := binary.LittleEndian.Uint32(buf[12:])
	binary.LittleEndian.PutUint32(buf[12:], lflag&^(uint32(ttyICANON|ttyECHO)))
	if err := m.Mem.WriteBytes(ttyAddr, buf); err != nil {
		t.Fatal(err)
	}
	if got := m.ioctl(0, ioctlTCSETS, ttyAddr); got != 0 {
		t.Fatalf("TCSETS = %#x, want 0", got)
	}
	if got := m.ioctl(2, ioctlTCGETS, ttyAddr); got != 0 {
		t.Fatalf("TCGETS on stderr = %#x, want 0", got)
	}
	got := make([]byte, 36)
	if err := m.Mem.ReadBytes(ttyAddr, got); err != nil {
		t.Fatal(err)
	}
	if l := binary.LittleEndian.Uint32(got[12:]); l&ttyICANON != 0 || l&ttyECHO != 0 {
		t.Errorf("c_lflag after TCSETS = %#x, want ICANON and ECHO clear", l)
	}

	ws := make([]byte, 8)
	binary.LittleEndian.PutUint16(ws[0:], 40)
	binary.LittleEndian.PutUint16(ws[2:], 120)
	if err := m.Mem.WriteBytes(ttyAddr, ws); err != nil {
		t.Fatal(err)
	}
	if ret := m.ioctl(1, ioctlTIOCSWINSZ, ttyAddr); ret != 0 {
		t.Fatalf("TIOCSWINSZ = %#x, want 0", ret)
	}
	if ret := m.ioctl(1, ioctlTIOCGWINSZ, ttyAddr); ret != 0 {
		t.Fatalf("TIOCGWINSZ = %#x, want 0", ret)
	}
	rows, _ := m.Mem.ReadUint16(ttyAddr)
	cols, _ := m.Mem.ReadUint16(ttyAddr + 2)
	if rows != 40 || cols != 120 {
		t.Errorf("winsize = %dx%d, want 120x40", cols, rows)
	}

	// An unhandled request on the terminal is ENOTTY, and a bad
	// buffer pointer is EFAULT.
	if ret := m.ioctl(0, 0x9999, ttyAddr); ret != enotty {
		t.Errorf("unknown ioctl = %#x, want ENOTTY", ret)
	}
	if ret := m.ioctl(0, ioctlTCGETS, 0xdead0000); ret != efault {
		t.Errorf("TCGETS to bad pointer = %#x, want EFAULT", ret)
	}
}

func TestIoctlTerminalFlushDiscardsStdin(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.Terminal = true
	m.Stdin = []byte("hello")
	if got := m.ioctl(0, ioctlTCGETS, ttyAddr); got != 0 {
		t.Fatalf("TCGETS = %#x, want 0", got)
	}
	// TCSETS leaves the input alone; TCSETSF flushes it.
	if got := m.ioctl(0, ioctlTCSETS, ttyAddr); got != 0 {
		t.Fatalf("TCSETS = %#x, want 0", got)
	}
	if n := m.readFd(0, ttyAddr, 2); n != 2 {
		t.Fatalf("read after TCSETS = %d, want 2", n)
	}
	if got := m.ioctl(0, ioctlTCSETSF, ttyAddr); got != 0 {
		t.Fatalf("TCSETSF = %#x, want 0", got)
	}
	if n := m.readFd(0, ttyAddr, 2); n != 0 {
		t.Errorf("read after TCSETSF = %d, want 0 (flushed to EOF)", n)
	}
}

func TestIoctlFilesAndPipesAreNotTTY(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.Terminal = true
	// A host file is not a tty even with the terminal enabled.
	path := t.TempDir() + "/f.txt"
	const pathAddr = 0x3800
	if err := m.Mem.WriteBytes(pathAddr, append([]byte(path), 0)); err != nil {
		t.Fatal(err)
	}
	fd := m.openat(atFDCWD, pathAddr, oCreat|2, 0o644)
	if fd >= 1<<63 {
		t.Fatalf("openat = %#x, want a descriptor", fd)
	}
	if got := m.ioctl(fd, ioctlTCGETS, ttyAddr); got != enotty {
		t.Errorf("TCGETS on file = %#x, want ENOTTY", got)
	}
	// Neither is a pipe.
	if ret := m.pipe2(pathAddr, 0); ret != 0 {
		t.Fatalf("pipe2 = %#x, want 0", ret)
	}
	raw, err := m.Mem.ReadUint64(pathAddr)
	if err != nil {
		t.Fatal(err)
	}
	rfd := uint64(uint32(raw))
	if got := m.ioctl(rfd, ioctlTIOCGWINSZ, ttyAddr); got != enotty {
		t.Errorf("TIOCGWINSZ on pipe = %#x, want ENOTTY", got)
	}
}
