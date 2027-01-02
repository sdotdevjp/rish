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

// readString performs one guest read on fd 0 and returns the bytes
// it delivered ("" for a zero-length read / EOF).
func readString(t *testing.T, m *Machine, count uint64) string {
	t.Helper()
	n := m.readFd(0, ttyAddr, count)
	if int64(n) < 0 {
		t.Fatalf("readFd = %#x, want a byte count", n)
	}
	buf := make([]byte, n)
	if n > 0 {
		if err := m.Mem.ReadBytes(ttyAddr, buf); err != nil {
			t.Fatal(err)
		}
	}
	return string(buf)
}

func TestTTYCanonicalEraseKillAndWerase(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.Terminal = true
	// "ab" + DEL erases b, "c" -> "ac"; ^U kills "junk";
	// "one two" + ^W erases "two", leaving "one " + "x".
	m.Stdin = []byte("ab\x7fc\njunk\x15keep\none two\x17x\n")
	if got := readString(t, m, 64); got != "ac\n" {
		t.Errorf("line 1 = %q, want %q", got, "ac\n")
	}
	if got := readString(t, m, 64); got != "keep\n" {
		t.Errorf("line 2 = %q, want %q", got, "keep\n")
	}
	if got := readString(t, m, 64); got != "one x\n" {
		t.Errorf("line 3 = %q, want %q", got, "one x\n")
	}
	if got := readString(t, m, 64); got != "" {
		t.Errorf("read at EOF = %q, want \"\"", got)
	}
}

func TestTTYCanonicalShortReadsStayInLine(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.Terminal = true
	m.Stdin = []byte("hello\nbye\n")
	if got := readString(t, m, 2); got != "he" {
		t.Errorf("read 1 = %q, want \"he\"", got)
	}
	if got := readString(t, m, 2); got != "ll" {
		t.Errorf("read 2 = %q, want \"ll\"", got)
	}
	if got := readString(t, m, 2); got != "o\n" {
		t.Errorf("read 3 = %q, want \"o\\n\" (never crosses the line)", got)
	}
	if got := readString(t, m, 64); got != "bye\n" {
		t.Errorf("read 4 = %q, want \"bye\\n\"", got)
	}
}

func TestTTYCanonicalVEOF(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.Terminal = true
	// ^D after input delivers that input; ^D on an empty line is
	// one zero-length read; input after it is a fresh line.
	m.Stdin = []byte("ab\x04\x04cd\n")
	if got := readString(t, m, 64); got != "ab" {
		t.Errorf("read 1 = %q, want \"ab\"", got)
	}
	if got := readString(t, m, 64); got != "" {
		t.Errorf("read 2 = %q, want \"\" (VEOF on empty line)", got)
	}
	if got := readString(t, m, 64); got != "cd\n" {
		t.Errorf("read 3 = %q, want \"cd\\n\"", got)
	}
}

func TestTTYInputTranslation(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.Terminal = true
	// Default termios has ICRNL: CR ends a line like NL.
	m.Stdin = []byte("one\rtwo\r")
	if got := readString(t, m, 64); got != "one\n" {
		t.Errorf("ICRNL line 1 = %q, want \"one\\n\"", got)
	}
	if got := readString(t, m, 64); got != "two\n" {
		t.Errorf("ICRNL line 2 = %q, want \"two\\n\"", got)
	}

	// IGNCR drops CR entirely (and wins over ICRNL, which stays
	// set here): "a\rb" cooks as one line "ab".
	m2 := New(0x10000, CodeAddr)
	m2.Terminal = true
	tty := m2.tty()
	tty.iflag |= ttyIGNCR
	m2.Stdin = []byte("a\rb\n")
	if got := readString(t, m2, 64); got != "ab\n" {
		t.Errorf("IGNCR line = %q, want \"ab\\n\"", got)
	}
}

func TestTTYCanonicalEcho(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.Terminal = true
	// Echo shows the typed line, the visual erase for DEL, and
	// the newline post-processed to CR NL by ONLCR.
	m.Stdin = []byte("ab\x7fc\n")
	if got := readString(t, m, 64); got != "ac\n" {
		t.Fatalf("line = %q, want \"ac\\n\"", got)
	}
	if got := string(m.Output); got != "ab\b \bc\r\n" {
		t.Errorf("echo = %q, want %q", got, "ab\b \bc\r\n")
	}
}

func TestTTYRawModePassesBytesAndEchoesNothing(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.Terminal = true
	tty := m.tty()
	tty.lflag &^= ttyICANON | ttyECHO
	// In raw mode ^D and DEL are ordinary bytes, reads cross
	// line boundaries, and nothing is echoed.
	m.Stdin = []byte("a\x04\x7f\nb")
	if got := readString(t, m, 3); got != "a\x04\x7f" {
		t.Errorf("raw read 1 = %q, want %q", got, "a\x04\x7f")
	}
	if got := readString(t, m, 64); got != "\nb" {
		t.Errorf("raw read 2 = %q, want \"\\nb\"", got)
	}
	if len(m.Output) != 0 {
		t.Errorf("echo in raw mode = %q, want none", m.Output)
	}
}

func TestTTYOutputPostProcessing(t *testing.T) {
	write := func(t *testing.T, m *Machine, s string) {
		t.Helper()
		if err := m.Mem.WriteBytes(ttyAddr, []byte(s)); err != nil {
			t.Fatal(err)
		}
		if n := m.writeFd(1, ttyAddr, uint64(len(s))); n != uint64(len(s)) {
			t.Fatalf("writeFd = %d, want %d (guest byte count)", n, len(s))
		}
	}

	m := New(0x10000, CodeAddr)
	m.Terminal = true
	// Default OPOST|ONLCR: NL expands to CR NL, a lone CR stays.
	write(t, m, "a\nb\rc\n")
	if got := string(m.Output); got != "a\r\nb\rc\r\n" {
		t.Errorf("ONLCR output = %q, want %q", got, "a\r\nb\rc\r\n")
	}

	// With OCRNL instead of ONLCR, CR becomes NL and NL stays.
	m2 := New(0x10000, CodeAddr)
	m2.Terminal = true
	m2.tty().oflag = ttyOPOST | ttyOCRNL
	write(t, m2, "a\rb\n")
	if got := string(m2.Output); got != "a\nb\n" {
		t.Errorf("OCRNL output = %q, want %q", got, "a\nb\n")
	}

	// Without the terminal there is no post-processing at all.
	m3 := New(0x10000, CodeAddr)
	write(t, m3, "a\n")
	if got := string(m3.Output); got != "a\n" {
		t.Errorf("no-terminal output = %q, want %q", got, "a\n")
	}
}

func TestTTYOutputONOCRAndONLRET(t *testing.T) {
	write := func(t *testing.T, m *Machine, s string) {
		t.Helper()
		if err := m.Mem.WriteBytes(ttyAddr, []byte(s)); err != nil {
			t.Fatal(err)
		}
		if n := m.writeFd(1, ttyAddr, uint64(len(s))); n != uint64(len(s)) {
			t.Fatalf("writeFd = %d, want %d (guest byte count)", n, len(s))
		}
	}
	newTTY := func(oflag uint32) *Machine {
		m := New(0x10000, CodeAddr)
		m.Terminal = true
		m.tty().oflag = oflag
		return m
	}

	// ONOCR: a CR at column 0 is dropped — at the start of the
	// output, after a CR, and after an ONLCR newline (whose own
	// inserted CR is dropped at column 0 too). A CR elsewhere
	// passes and resets the column.
	m := newTTY(ttyOPOST | ttyONLCR | ttyONOCR)
	write(t, m, "\r")
	write(t, m, "a\r\rb\n")
	write(t, m, "\rc")
	if got := string(m.Output); got != "a\rb\r\nc" {
		t.Errorf("ONOCR output = %q, want %q", got, "a\rb\r\nc")
	}

	// The column carries across writes, and a tab or a
	// backspace moves it: after "a" a CR passes, after a tab a
	// CR passes, and a backspace back to column 0 makes the
	// next CR drop.
	m2 := newTTY(ttyOPOST | ttyONOCR)
	write(t, m2, "a")
	write(t, m2, "\r")
	write(t, m2, "\t\r")
	write(t, m2, "x\b\r")
	write(t, m2, "y")
	if got := string(m2.Output); got != "a\r\t\rx\by" {
		t.Errorf("ONOCR column output = %q, want %q", got, "a\r\t\rx\by")
	}

	// ONLRET: NL resets the column, so a CR right after a bare
	// NL is at column 0 and ONOCR drops it. Without ONLRET the
	// same NL leaves the column alone and the CR passes.
	m3 := newTTY(ttyOPOST | ttyONOCR | ttyONLRET)
	write(t, m3, "a\n\rb")
	if got := string(m3.Output); got != "a\nb" {
		t.Errorf("ONLRET output = %q, want %q", got, "a\nb")
	}
	m4 := newTTY(ttyOPOST | ttyONOCR)
	write(t, m4, "a\n\rb")
	if got := string(m4.Output); got != "a\n\rb" {
		t.Errorf("no-ONLRET output = %q, want %q", got, "a\n\rb")
	}

	// A CR that OCRNL turns into NL follows the NL rule: with
	// ONLRET it resets the column (the next CR, itself turned
	// into NL, is unaffected by ONOCR), without ONLRET a
	// following real CR still sees the old column.
	m5 := newTTY(ttyOPOST | ttyOCRNL | ttyONOCR | ttyONLRET)
	write(t, m5, "a\r\rb")
	if got := string(m5.Output); got != "a\n\nb" {
		t.Errorf("OCRNL+ONLRET output = %q, want %q", got, "a\n\nb")
	}

	// Without OPOST none of this applies: CR passes at column 0.
	m6 := newTTY(ttyONOCR | ttyONLRET)
	write(t, m6, "\ra")
	if got := string(m6.Output); got != "\ra" {
		t.Errorf("no-OPOST output = %q, want %q", got, "\ra")
	}
}

func TestTTYFlushClearsCookedLine(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.Terminal = true
	m.Stdin = []byte("hello\nrest\n")
	// Cook the first line with a short read, then flush: the
	// unread rest of the cooked line and all raw input go away.
	if got := readString(t, m, 2); got != "he" {
		t.Fatalf("read = %q, want \"he\"", got)
	}
	if got := m.ioctl(0, ioctlTCGETS, ttyAddr); got != 0 {
		t.Fatalf("TCGETS = %#x, want 0", got)
	}
	if got := m.ioctl(0, ioctlTCSETSF, ttyAddr); got != 0 {
		t.Fatalf("TCSETSF = %#x, want 0", got)
	}
	if got := readString(t, m, 64); got != "" {
		t.Errorf("read after flush = %q, want \"\" (everything discarded)", got)
	}
}

// ttySigSetup returns a terminal machine mid-read-syscall: pc
// just past the read ecall, a7 naming read, sp set, and the
// given disposition installed for sig.
func ttySigSetup(t *testing.T, sig int, a sigAction) *Machine {
	t.Helper()
	m := New(0x10000, CodeAddr)
	m.Terminal = true
	m.CPU.PC = 0x2000 // the instruction after the read ecall
	m.CPU.SetReg(17, SysRead)
	m.CPU.SetReg(2, 0x8000)
	m.CPU.SetReg(10, 0)       // a0: the read's descriptor
	m.CPU.SetReg(11, ttyAddr) // a1: the read's buffer
	writeAction(t, m, ttyAddr+0x800, a)
	if ret := m.rtSigaction(sig, ttyAddr+0x800, 0, 8); ret != 0 {
		t.Fatalf("rtSigaction = %#x, want 0", ret)
	}
	return m
}

func TestTTYISIGIgnoredFlushesLineKeepsRest(t *testing.T) {
	m := ttySigSetup(t, sigInt, sigAction{handler: sigIgn})
	// ^C flushes the "ab" cooked before it; the input after it
	// is a fresh line, as the kernel processes characters in
	// order (measured on a host pty: the slave read returns
	// "cd\n" for this input).
	m.Stdin = []byte("ab\x03cd\n")
	if got := readString(t, m, 64); got != "cd\n" {
		t.Errorf("read = %q, want %q", got, "cd\n")
	}
	if got := string(m.Output); got != "ab^Ccd\r\n" {
		t.Errorf("echo = %q, want %q", got, "ab^Ccd\r\n")
	}
	if m.ExitCode != nil {
		t.Errorf("exit code = %d, want none (SIGINT ignored)", *m.ExitCode)
	}
}

func TestTTYISIGDefaultTerminates(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.Terminal = true
	m.Stdin = []byte("ab\x03cd\n")
	m.readFd(0, ttyAddr, 64)
	if m.ExitCode == nil || *m.ExitCode != 128+sigInt {
		t.Fatalf("exit code = %v, want %d (128+SIGINT)", m.ExitCode, 128+sigInt)
	}
	if m.exitSig != sigInt {
		t.Errorf("exitSig = %d, want SIGINT", m.exitSig)
	}
}

func TestTTYISIGHandlerInterruptsRead(t *testing.T) {
	m := ttySigSetup(t, sigInt, sigAction{handler: 0x5000})
	m.Stdin = []byte("ab\x03cd\n")
	m.readFd(0, ttyAddr, 64)
	if !m.sigDelivered {
		t.Fatal("handler was not entered")
	}
	if m.CPU.PC != 0x5000 {
		t.Fatalf("pc = %#x, want handler 0x5000", m.CPU.PC)
	}
	frame := m.CPU.Reg(2)
	// siginfo: signo, then SI_KERNEL as the code at offset 8.
	if v, _ := m.Mem.ReadUint32(frame); v != sigInt {
		t.Errorf("si_signo = %d, want SIGINT", v)
	}
	if v, _ := m.Mem.ReadUint32(frame + 8); v != siCodeKernel {
		t.Errorf("si_code = %#x, want SI_KERNEL (%#x)", v, siCodeKernel)
	}
	// The saved context resumes past the ecall with -EINTR.
	mc := frame + sigUC + sigUCMctx
	if v, _ := m.Mem.ReadUint64(mc); v != 0x2000 {
		t.Errorf("saved pc = %#x, want 0x2000 (after the ecall)", v)
	}
	if v, _ := m.Mem.ReadUint64(mc + 10*8); v != eintr {
		t.Errorf("saved a0 = %#x, want -EINTR (%#x)", v, eintr)
	}
}

func TestTTYISIGRestartRearmsRead(t *testing.T) {
	m := ttySigSetup(t, sigQuit, sigAction{handler: 0x5000, flags: saRestart})
	m.Stdin = []byte("x\x1cy\n")
	m.readFd(0, ttyAddr, 64)
	if !m.sigDelivered {
		t.Fatal("handler was not entered")
	}
	frame := m.CPU.Reg(2)
	mc := frame + sigUC + sigUCMctx
	// Under SA_RESTART the saved pc is the read ecall itself,
	// so sigreturn re-executes the read, and the saved a0 is
	// the read's own first argument (its descriptor).
	if v, _ := m.Mem.ReadUint64(mc); v != 0x2000-4 {
		t.Errorf("saved pc = %#x, want 0x1ffc (the read ecall)", v)
	}
	if v, _ := m.Mem.ReadUint64(mc + 10*8); v != 0 {
		t.Errorf("saved a0 = %#x, want the read descriptor 0", v)
	}
}

func TestTTYISIGBlockedPendsAndReadContinues(t *testing.T) {
	m := ttySigSetup(t, sigInt, sigAction{handler: 0x5000})
	m.sigMask |= sigBit(sigInt)
	m.Stdin = []byte("ab\x03cd\n")
	if got := readString(t, m, 64); got != "cd\n" {
		t.Errorf("read = %q, want %q", got, "cd\n")
	}
	if m.sigDelivered {
		t.Error("blocked signal was delivered")
	}
	if m.sigPending&sigBit(sigInt) == 0 {
		t.Error("blocked signal is not pending")
	}
}

func TestTTYISIGNoFlshKeepsLine(t *testing.T) {
	m := ttySigSetup(t, sigInt, sigAction{handler: sigIgn})
	m.tty().lflag |= ttyNOFLSH
	m.Stdin = []byte("ab\x03cd\n")
	if got := readString(t, m, 64); got != "abcd\n" {
		t.Errorf("read = %q, want %q (NOFLSH keeps the line)", got, "abcd\n")
	}
}

func TestTTYISIGDisabledPassesDataAndSuspIgnored(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.Terminal = true
	m.tty().lflag &^= ttyISIG
	m.Stdin = []byte("a\x03b\n")
	if got := readString(t, m, 64); got != "a\x03b\n" {
		t.Errorf("ISIG off read = %q, want %q", got, "a\x03b\n")
	}

	// VSUSP raises SIGTSTP, whose default here is to be
	// ignored (a stopped process could never be continued):
	// the line before ^Z is flushed and the read goes on.
	m2 := New(0x10000, CodeAddr)
	m2.Terminal = true
	m2.Stdin = []byte("ab\x1acd\n")
	if got := readString(t, m2, 64); got != "cd\n" {
		t.Errorf("^Z read = %q, want %q", got, "cd\n")
	}
	if m2.ExitCode != nil {
		t.Errorf("exit code = %d, want none (SIGTSTP ignored)", *m2.ExitCode)
	}
}

func TestTTYISIGRawModeInterrupts(t *testing.T) {
	m := ttySigSetup(t, sigInt, sigAction{handler: 0x5000})
	tty := m.tty()
	tty.lflag &^= ttyICANON | ttyECHO
	m.Stdin = []byte("\x03rest")
	m.readFd(0, ttyAddr, 64)
	if !m.sigDelivered || m.CPU.PC != 0x5000 {
		t.Errorf("raw ^C: delivered=%v pc=%#x, want handler entered", m.sigDelivered, m.CPU.PC)
	}
}

func TestTTYIXONHoldsAndReleasesOutput(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.Terminal = true
	write := func(s string) {
		t.Helper()
		if err := m.Mem.WriteBytes(ttyAddr, []byte(s)); err != nil {
			t.Fatal(err)
		}
		if n := m.writeFd(1, ttyAddr, uint64(len(s))); n != uint64(len(s)) {
			t.Fatalf("writeFd = %d, want %d (held output still counts)", n, len(s))
		}
	}
	// ^S opens the first line's cook and stops output: the
	// line's echo and a guest write are held. ^Q in the second
	// line releases them, in order, before its own echo.
	m.Stdin = []byte("\x13one\n\x11two\n")
	if got := readString(t, m, 64); got != "one\n" {
		t.Fatalf("read 1 = %q, want %q", got, "one\n")
	}
	write("W1")
	if got := string(m.Output); got != "" {
		t.Fatalf("output while stopped = %q, want held (empty)", got)
	}
	if got := readString(t, m, 64); got != "two\n" {
		t.Fatalf("read 2 = %q, want %q", got, "two\n")
	}
	if got := string(m.Output); got != "one\r\nW1two\r\n" {
		t.Errorf("output after ^Q = %q, want %q", got, "one\r\nW1two\r\n")
	}
	write("W2")
	if got := string(m.Output); got != "one\r\nW1two\r\nW2" {
		t.Errorf("output after restart = %q, want W2 appended", got)
	}
}

func TestTTYIXONOffPassesControlChars(t *testing.T) {
	m := New(0x10000, CodeAddr)
	m.Terminal = true
	tty := m.tty()
	tty.lflag &^= ttyICANON | ttyECHO
	tty.iflag &^= ttyIXON
	m.Stdin = []byte("\x13\x11")
	if got := readString(t, m, 64); got != "\x13\x11" {
		t.Errorf("IXON off read = %q, want %q", got, "\x13\x11")
	}
}

func TestTTYISIGFlushDropsHeldOutput(t *testing.T) {
	m := ttySigSetup(t, sigInt, sigAction{handler: sigIgn})
	m.Stdin = []byte("\x13one\n\x03\n\x11x\n")
	if got := readString(t, m, 64); got != "one\n" {
		t.Fatalf("read 1 = %q, want %q", got, "one\n")
	}
	if err := m.Mem.WriteBytes(ttyAddr, []byte("W1")); err != nil {
		t.Fatal(err)
	}
	m.writeFd(1, ttyAddr, 2) // held behind VSTOP
	// The ^C line: the flush drops the held echo and W1, the
	// ignored signal lets the (empty) line complete.
	if got := readString(t, m, 64); got != "\n" {
		t.Fatalf("read 2 = %q, want %q", got, "\n")
	}
	if got := readString(t, m, 64); got != "x\n" {
		t.Fatalf("read 3 = %q, want %q", got, "x\n")
	}
	// ^Q released nothing: only the post-flush echoes remain.
	if got := string(m.Output); got != "^C\r\nx\r\n" {
		t.Errorf("output = %q, want %q", got, "^C\r\nx\r\n")
	}
}
