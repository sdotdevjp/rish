package machine

import "encoding/binary"

// A virtual terminal for the standard descriptors, opt-in through
// Machine.Terminal (the CLI's --tty flag). Without it there is no
// terminal at all: the stdin buffer and the captured output are not
// a tty, every terminal ioctl on them returns ENOTTY, and musl's
// isatty — which probes with TIOCGWINSZ — correctly answers 0.
// Claiming otherwise by default would flip programs that are in
// fact reading a buffer into interactive behaviour (BusyBox ash
// selects interactive mode when fds 0 and 1 both look like a tty)
// that the buffer cannot serve.
//
// With the terminal enabled, fds 0, 1 and 2 are one terminal
// device, as on a real console: they share one termios and one
// window size, kept in a ttyState the Machine points at, so a
// forked child's tcsetattr is visible to its parent afterwards,
// exactly as a change to the shared terminal would be. Host files
// and pipes are never a tty, an unopened descriptor is EBADF, and
// an unhandled request on the terminal is ENOTTY, all as the
// kernel answers.
//
// There is no line discipline behind the state: input is not
// echoed, edited or cooked, output is not post-processed (no
// ONLCR translation), and there is no job control. tcsetattr only
// records the attributes, plus the two effects that are observable
// in this model: TCSETS and TCSETSW are the same because writes
// never pend, and TCSETSF also discards unread stdin, the flush it
// names. Request numbers and layouts follow asm-generic: ioctl is
// syscall 29, TCGETS 0x5401, TCSETS 0x5402, TCSETSW 0x5403,
// TCSETSF 0x5404, TIOCGWINSZ 0x5413, TIOCSWINSZ 0x5414, the kernel
// struct termios is 36 bytes (four tcflag_t, a c_line byte and
// c_cc[19]; the speed fields exist only in struct termios2), and
// struct winsize is four uint16s.

const (
	ioctlTCGETS     = 0x5401
	ioctlTCSETS     = 0x5402
	ioctlTCSETSW    = 0x5403
	ioctlTCSETSF    = 0x5404
	ioctlTIOCGWINSZ = 0x5413
	ioctlTIOCSWINSZ = 0x5414
)

// termios flag values (asm-generic termbits), for the default
// attributes below, which copy the kernel's tty_std_termios.
const (
	ttyICRNL   = 0x0100
	ttyIXON    = 0x0400
	ttyOPOST   = 0x0001
	ttyONLCR   = 0x0004
	ttyB38400  = 0x000f
	ttyCS8     = 0x0030
	ttyCREAD   = 0x0080
	ttyHUPCL   = 0x0400
	ttyISIG    = 0x0001
	ttyICANON  = 0x0002
	ttyECHO    = 0x0008
	ttyECHOE   = 0x0010
	ttyECHOK   = 0x0020
	ttyECHOCTL = 0x0200
	ttyECHOKE  = 0x0800
	ttyIEXTEN  = 0x8000
)

// ttyState is the shared state of the one virtual terminal.
type ttyState struct {
	iflag, oflag, cflag, lflag uint32
	line                       byte
	cc                         [19]byte
	rows, cols                 uint16
	xpixel, ypixel             uint16
}

// defaultTTY returns the kernel's standard termios
// (tty_std_termios with INIT_C_CC) and an 80x24 window.
func defaultTTY() *ttyState {
	return &ttyState{
		iflag: ttyICRNL | ttyIXON,
		oflag: ttyOPOST | ttyONLCR,
		cflag: ttyB38400 | ttyCS8 | ttyCREAD | ttyHUPCL,
		lflag: ttyISIG | ttyICANON | ttyECHO | ttyECHOE | ttyECHOK |
			ttyECHOCTL | ttyECHOKE | ttyIEXTEN,
		cc: [19]byte{
			3,   // VINTR  ^C
			28,  // VQUIT  ^\
			127, // VERASE ^?
			21,  // VKILL  ^U
			4,   // VEOF   ^D
			0,   // VTIME
			1,   // VMIN
			0,   // VSWTC
			17,  // VSTART ^Q
			19,  // VSTOP  ^S
			26,  // VSUSP  ^Z
			0,   // VEOL
			18,  // VREPRINT ^R
			15,  // VDISCARD ^O
			23,  // VWERASE ^W
			22,  // VLNEXT ^V
			0,   // VEOL2
			0, 0,
		},
		rows: 24,
		cols: 80,
	}
}

// tty returns the terminal state, creating it on first use. It is
// only consulted when Machine.Terminal is set.
func (m *Machine) tty() *ttyState {
	if m.ttyState == nil {
		m.ttyState = defaultTTY()
	}
	return m.ttyState
}

// isTTY reports whether fd names the virtual terminal: an open
// standard descriptor while the terminal is enabled.
func (m *Machine) isTTY(fd uint64) bool {
	if !m.Terminal {
		return false
	}
	d := m.desc(fd)
	return d != nil && (d.kind == descStdin || d.kind == descOutput)
}

// termiosBytes encodes the kernel struct termios (36 bytes).
func (t *ttyState) termiosBytes() []byte {
	buf := make([]byte, 36)
	binary.LittleEndian.PutUint32(buf[0:], t.iflag)
	binary.LittleEndian.PutUint32(buf[4:], t.oflag)
	binary.LittleEndian.PutUint32(buf[8:], t.cflag)
	binary.LittleEndian.PutUint32(buf[12:], t.lflag)
	buf[16] = t.line
	copy(buf[17:], t.cc[:])
	return buf
}

// setTermios decodes a kernel struct termios into t.
func (t *ttyState) setTermios(buf []byte) {
	t.iflag = binary.LittleEndian.Uint32(buf[0:])
	t.oflag = binary.LittleEndian.Uint32(buf[4:])
	t.cflag = binary.LittleEndian.Uint32(buf[8:])
	t.lflag = binary.LittleEndian.Uint32(buf[12:])
	t.line = buf[16]
	copy(t.cc[:], buf[17:36])
}

// ioctl serves syscall 29 for the descriptor kinds rish has. See
// the file comment for the terminal policy.
func (m *Machine) ioctl(fd, req, arg uint64) uint64 {
	d := m.desc(fd)
	if d == nil {
		return ebadf
	}
	if !m.isTTY(fd) {
		return enotty
	}
	t := m.tty()
	switch req {
	case ioctlTCGETS:
		if err := m.Mem.WriteBytes(arg, t.termiosBytes()); err != nil {
			return efault
		}
		return 0
	case ioctlTCSETS, ioctlTCSETSW, ioctlTCSETSF:
		buf := make([]byte, 36)
		if err := m.Mem.ReadBytes(arg, buf); err != nil {
			return efault
		}
		t.setTermios(buf)
		if req == ioctlTCSETSF {
			// The flush: unread input on the terminal is
			// discarded, which here is the stdin buffer.
			if sd := m.desc(0); sd != nil && sd.kind == descStdin {
				sd.pos = uint64(len(m.Stdin))
			}
		}
		return 0
	case ioctlTIOCGWINSZ:
		buf := make([]byte, 8)
		binary.LittleEndian.PutUint16(buf[0:], t.rows)
		binary.LittleEndian.PutUint16(buf[2:], t.cols)
		binary.LittleEndian.PutUint16(buf[4:], t.xpixel)
		binary.LittleEndian.PutUint16(buf[6:], t.ypixel)
		if err := m.Mem.WriteBytes(arg, buf); err != nil {
			return efault
		}
		return 0
	case ioctlTIOCSWINSZ:
		buf := make([]byte, 8)
		if err := m.Mem.ReadBytes(arg, buf); err != nil {
			return efault
		}
		t.rows = binary.LittleEndian.Uint16(buf[0:])
		t.cols = binary.LittleEndian.Uint16(buf[2:])
		t.xpixel = binary.LittleEndian.Uint16(buf[4:])
		t.ypixel = binary.LittleEndian.Uint16(buf[6:])
		return 0
	}
	return enotty
}
