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
// Behind the state sits a small line discipline (see the second
// half of this file): input translation (IGNCR / ICRNL / INLCR),
// canonical-mode editing (VERASE / VKILL / VWERASE / VEOF / VEOL),
// echo (ECHO / ECHOE / ECHOK / ECHOKE / ECHOCTL / ECHONL), output
// post-processing (OPOST with ONLCR / OCRNL, and ONOCR /
// ONLRET driven by a tracked output column), ISIG signal
// characters (VINTR / VQUIT / VSUSP raise SIGINT / SIGQUIT /
// SIGTSTP through the ordinary signal machinery, with the
// kernel's flush of the input accumulated so far — input after
// the character is untouched, as the kernel processes characters
// in order — unless NOFLSH is set; a caught signal interrupts
// the read with -EINTR after the handler runs, or restarts it
// under SA_RESTART) and IXON flow control (VSTOP holds guest
// output and echo in a queue the guest's writes still report as
// written — a real terminal blocks the writer instead, which a
// sequential model cannot do without deadlocking on the VSTART
// that would never be read — and VSTART releases the queue).
// What it does not do: VREPRINT / VDISCARD (VDISCARD is not
// supported under Linux at all, per the termios man page), and
// VTIME (the input buffer is either present or at EOF, so a
// non-canonical read never waits).
// tcsetattr records the attributes, plus the two effects that are
// observable in this model: TCSETS and TCSETSW are the same
// because writes never pend, and TCSETSF also discards unread
// stdin, the flush it names. Request numbers and layouts follow
// asm-generic: ioctl is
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
	ttyINLCR   = 0x0040
	ttyIGNCR   = 0x0080
	ttyICRNL   = 0x0100
	ttyIXON    = 0x0400
	ttyOPOST   = 0x0001
	ttyONLCR   = 0x0004
	ttyOCRNL   = 0x0008
	ttyONOCR   = 0x0010
	ttyONLRET  = 0x0020
	ttyB38400  = 0x000f
	ttyCS8     = 0x0030
	ttyCREAD   = 0x0080
	ttyHUPCL   = 0x0400
	ttyISIG    = 0x0001
	ttyICANON  = 0x0002
	ttyECHO    = 0x0008
	ttyECHOE   = 0x0010
	ttyECHOK   = 0x0020
	ttyECHONL  = 0x0040
	ttyECHOCTL = 0x0200
	ttyECHOKE  = 0x0800
	ttyIEXTEN  = 0x8000
	ttyNOFLSH  = 0x0080
)

// Signals the ISIG characters raise (asm-generic numbering).
const (
	sigInt  = 2  // SIGINT, from VINTR
	sigQuit = 3  // SIGQUIT, from VQUIT
	sigTstp = 20 // SIGTSTP, from VSUSP
)

// Indices into c_cc (asm-generic termios).
const (
	ccVINTR   = 0
	ccVQUIT   = 1
	ccVERASE  = 2
	ccVKILL   = 3
	ccVEOF    = 4
	ccVTIME   = 5
	ccVMIN    = 6
	ccVSTART  = 8
	ccVSTOP   = 9
	ccVSUSP   = 10
	ccVEOL    = 11
	ccVWERASE = 14
)

// ttyState is the shared state of the one virtual terminal.
type ttyState struct {
	iflag, oflag, cflag, lflag uint32
	line                       byte
	cc                         [19]byte
	rows, cols                 uint16
	xpixel, ypixel             uint16

	// Line discipline input state: cooked holds canonical-mode
	// bytes that have been edited and echoed but not yet read
	// (a read smaller than the line leaves the rest here), and
	// eofPending records that a VEOF on an empty line ended the
	// last cook, so the next read returns 0 once before any
	// further input is cooked.
	cooked     []byte
	eofPending bool

	// IXON output state: stopped records that a VSTOP character
	// has suspended output, and held queues the post-processed
	// bytes (guest writes and echo alike) until a VSTART releases
	// them into the captured output, in order.
	stopped bool
	held    []byte

	// Output column: the kernel's idea of the current output
	// column, advanced by post-processing as bytes are emitted
	// (held bytes included: they are processed in order, so the
	// column they leave behind is the column their release will
	// show). It drives ONOCR (no CR at column 0) and is reset by
	// CR and, under ONLRET, by NL.
	column int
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
			// discarded, which here is the stdin buffer plus
			// any cooked-but-unread canonical line.
			if sd := m.desc(0); sd != nil && sd.kind == descStdin {
				sd.pos = uint64(len(m.Stdin))
			}
			t.cooked = nil
			t.eofPending = false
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

// --- Line discipline -------------------------------------------------
//
// The functions below run only while the terminal is enabled and
// only on the terminal's own descriptors: readFd routes the stdin
// description here, and writeFd routes output descriptions through
// ttyOutput. Host files, pipes and sockets never pass through.

// ttyOutput applies output post-processing to bytes headed for the
// captured output: with OPOST clear the bytes pass unchanged; with
// it set, ONLCR turns NL into CR NL, OCRNL turns CR into NL, ONOCR
// drops a CR at column 0, and ONLRET makes NL reset the column as
// CR does. The transform is per byte, but it carries the output
// column in t across calls, so it is safe across the chunk
// boundaries of writeFd and writevFd. Column tracking follows the
// kernel: a printable byte advances by one (bytes, not runes —
// only the zero / non-zero distinction and the tab stops are
// observable through ONOCR), a tab advances to the next multiple
// of eight, a backspace steps back one (never below zero), other
// control bytes do not move, CR resets to zero, and NL resets
// only when it emitted a CR through ONLCR or when ONLRET is set —
// a bare NL otherwise leaves the column where it was, which is
// the staircase effect ONLRET exists to cure. A CR that OCRNL
// turns into NL is an NL for column purposes, not a CR.
func (t *ttyState) ttyOutput(data []byte) []byte {
	if t.oflag&ttyOPOST == 0 {
		return data
	}
	out := make([]byte, 0, len(data))
	for _, b := range data {
		switch b {
		case '\r':
			if t.oflag&ttyOCRNL != 0 {
				out = append(out, '\n')
				if t.oflag&ttyONLRET != 0 {
					t.column = 0
				}
				continue
			}
			if t.oflag&ttyONOCR != 0 && t.column == 0 {
				continue
			}
			out = append(out, '\r')
			t.column = 0
		case '\n':
			if t.oflag&ttyONLCR != 0 {
				// The CR ONLCR inserts is itself subject
				// to ONOCR: at column 0 it is dropped,
				// and the column is 0 either way after
				// it, as it is after the NL.
				if t.oflag&ttyONOCR == 0 || t.column != 0 {
					out = append(out, '\r')
				}
				out = append(out, '\n')
				t.column = 0
				continue
			}
			out = append(out, '\n')
			if t.oflag&ttyONLRET != 0 {
				t.column = 0
			}
		case '\t':
			out = append(out, b)
			t.column = (t.column | 7) + 1
		case '\b':
			out = append(out, b)
			if t.column > 0 {
				t.column--
			}
		default:
			out = append(out, b)
			if b >= 0x20 && b != 0x7f {
				t.column++
			}
		}
	}
	return out
}

// ttyEmit sends post-processed bytes toward the captured output:
// while IXON flow control has output stopped they queue in
// t.held instead, and ttyResume releases them.
func (m *Machine) ttyEmit(t *ttyState, data []byte) {
	data = t.ttyOutput(data)
	if t.stopped {
		t.held = append(t.held, data...)
		return
	}
	m.Output = append(m.Output, data...)
}

// ttyResume releases output suspended by VSTOP: the held bytes
// reach the captured output in the order they were written.
func (m *Machine) ttyResume(t *ttyState) {
	if !t.stopped {
		return
	}
	t.stopped = false
	m.Output = append(m.Output, t.held...)
	t.held = nil
}

// ttyEcho writes input echo to the captured output, through the
// same post-processing and flow control guest output gets.
func (m *Machine) ttyEcho(t *ttyState, data ...byte) {
	m.ttyEmit(t, data)
}

// ttyEchoChar echoes one regular input byte: control characters
// show in caret form under ECHOCTL (DEL as ^?), as the kernel
// presents them; tab and newline echo as themselves.
func (m *Machine) ttyEchoChar(t *ttyState, b byte) {
	if t.lflag&ttyECHO == 0 {
		return
	}
	if t.lflag&ttyECHOCTL != 0 && (b < 0x20 && b != '\t' && b != '\n' || b == 0x7f) {
		m.ttyEcho(t, '^', b^0x40)
		return
	}
	m.ttyEcho(t, b)
}

// ttyEchoErase echoes the removal of one character by an editing
// key: a visual erase (BS SP BS) under ECHOE, the key itself
// otherwise.
func (m *Machine) ttyEchoErase(t *ttyState, key byte) {
	if t.lflag&ttyECHO == 0 {
		return
	}
	if t.lflag&ttyECHOE != 0 {
		m.ttyEcho(t, '\b', ' ', '\b')
		return
	}
	m.ttyEchoChar(t, key)
}

// translateInput applies the input flag translations to one raw
// byte and reports whether the byte survives: IGNCR drops CR
// outright (and wins over ICRNL), ICRNL turns a surviving CR into
// NL, and INLCR turns NL into CR.
func (t *ttyState) translateInput(b byte) (byte, bool) {
	if b == '\r' {
		if t.iflag&ttyIGNCR != 0 {
			return 0, false
		}
		if t.iflag&ttyICRNL != 0 {
			return '\n', true
		}
		return b, true
	}
	if b == '\n' && t.iflag&ttyINLCR != 0 {
		return '\r', true
	}
	return b, true
}

// signalChar reports whether b is one of the ISIG signal
// characters (VINTR / VQUIT / VSUSP, each disabled by a zero
// c_cc entry) and which signal it raises. The check runs after
// input translation and before the editing characters, as in
// the kernel, so a byte a program assigned to two roles raises
// the signal.
func (t *ttyState) signalChar(b byte) (int, bool) {
	if t.lflag&ttyISIG == 0 {
		return 0, false
	}
	switch {
	case t.cc[ccVINTR] != 0 && b == t.cc[ccVINTR]:
		return sigInt, true
	case t.cc[ccVQUIT] != 0 && b == t.cc[ccVQUIT]:
		return sigQuit, true
	case t.cc[ccVSUSP] != 0 && b == t.cc[ccVSUSP]:
		return sigTstp, true
	}
	return 0, false
}

// flowChar applies IXON flow control to one input byte and
// reports whether the byte was consumed by it: VSTOP suspends
// output, VSTART releases what VSTOP held. With IXON clear, or
// the c_cc entry zero, the characters are ordinary data.
func (m *Machine) flowChar(t *ttyState, b byte) bool {
	if t.iflag&ttyIXON == 0 {
		return false
	}
	switch {
	case t.cc[ccVSTOP] != 0 && b == t.cc[ccVSTOP]:
		t.stopped = true
		return true
	case t.cc[ccVSTART] != 0 && b == t.cc[ccVSTART]:
		m.ttyResume(t)
		return true
	}
	return false
}

// ttySignalChar carries out one ISIG signal character: unless
// NOFLSH is set, the input accumulated so far is flushed — the
// cooked-but-unread bytes and the output held by flow control
// are dropped, and the caller drops the line or read it was in
// the middle of (flushed reports whether it must) — the
// character is echoed in caret form, and the signal is
// generated with SI_KERNEL through the ordinary machinery.
// Input after the character is not touched: the kernel
// processes characters in order, so a flush reaches only what
// came before. abort reports that the read cannot continue:
// the process died of the signal, or a handler was entered —
// the interrupted context then resumes with -EINTR in a0, or,
// under SA_RESTART on a plain read, with the read ecall itself
// as the saved pc and the read's own fd in the saved a0, so
// rt_sigreturn re-executes the read from the post-flush input. A blocked signal pends and an ignored
// one is dropped, and the read goes on either way.
func (m *Machine) ttySignalChar(t *ttyState, b byte, sig int, fd uint64) (abort, flushed bool) {
	flushed = t.lflag&ttyNOFLSH == 0
	if flushed {
		t.cooked = nil
		t.eofPending = false
		t.held = nil
	}
	m.ttyEchoChar(t, b)
	a := m.sigActions[sig]
	if a.handler != sigDfl && a.handler != sigIgn && a.flags&saRestart != 0 &&
		m.CPU.Reg(17) == SysRead {
		// The frame saves the read ecall, not past it. If the
		// signal is not delivered after all (blocked, so it
		// pends), the pc goes back; a delivery has already
		// replaced it with the handler address.
		pc := m.CPU.PC
		m.CPU.PC = pc - 4
		m.sendSignal(sig, siCodeKernel, m.pidVal(), fd)
		if m.CPU.PC == pc-4 {
			m.CPU.PC = pc
		}
	} else {
		m.sendSignal(sig, siCodeKernel, m.pidVal(), eintr)
	}
	return m.sigDelivered || m.ExitCode != nil, flushed
}

// readTTY serves a read on the terminal's stdin description.
func (m *Machine) readTTY(fd uint64, d *fileDesc, buf, count uint64) uint64 {
	t := m.tty()
	if t.lflag&ttyICANON != 0 {
		return m.readTTYCanonical(fd, d, t, buf, count)
	}
	// Non-canonical: bytes are available as they come. VMIN and
	// VTIME have no wait to shape here — the buffer is present
	// in full or exhausted — so a read takes what translation
	// leaves of it, up to count, and 0 means EOF.
	var out []byte
	for d.pos < uint64(len(m.Stdin)) && uint64(len(out)) < count {
		raw := m.Stdin[d.pos]
		d.pos++
		b, ok := t.translateInput(raw)
		if !ok {
			continue
		}
		if m.flowChar(t, b) {
			continue
		}
		if sig, ok := t.signalChar(b); ok {
			abort, flushed := m.ttySignalChar(t, b, sig, fd)
			if abort {
				return 0
			}
			if flushed {
				out = out[:0]
			}
			continue
		}
		out = append(out, b)
		m.ttyEchoChar(t, b)
	}
	if len(out) == 0 {
		return 0
	}
	if err := m.Mem.WriteBytes(buf, out); err != nil {
		return efault
	}
	return uint64(len(out))
}

// readTTYCanonical serves a canonical-mode read: input is cooked
// one line at a time (see cookLine), a read never crosses a line
// boundary, and a short read leaves the rest of the line for the
// next one.
func (m *Machine) readTTYCanonical(fd uint64, d *fileDesc, t *ttyState, buf, count uint64) uint64 {
	if len(t.cooked) == 0 {
		if t.eofPending {
			t.eofPending = false
			return 0
		}
		if m.cookLine(d, t, fd) {
			// A signal character aborted the cook: the
			// process died, or a handler was entered and
			// the interrupted context resumes with the
			// value ttySignalChar arranged (or re-executes
			// the read under SA_RESTART).
			return 0
		}
		if len(t.cooked) == 0 {
			// Either the raw input is exhausted (EOF) or a
			// VEOF on an empty line asked for a zero read.
			t.eofPending = false
			return 0
		}
	}
	n := count
	if uint64(len(t.cooked)) < n {
		n = uint64(len(t.cooked))
	}
	if n == 0 {
		return 0
	}
	if err := m.Mem.WriteBytes(buf, t.cooked[:n]); err != nil {
		return efault
	}
	t.cooked = t.cooked[n:]
	return n
}

// cookLine consumes raw stdin up to and including the next line
// terminator (NL, VEOL, or VEOF), applying the editing characters
// and echo as it goes, and leaves the finished line in t.cooked.
// The end of the raw buffer also ends the line: the buffer is all
// the input there will ever be, so a final unterminated line is
// delivered rather than waited on forever. A VEOF on an empty
// line leaves t.cooked empty and sets t.eofPending, which the
// caller turns into one zero-length read; a VEOF after some input
// delivers that input and is then forgotten, as on Linux. The
// return value reports that a signal character aborted the cook
// (see ttySignalChar); a signal that is blocked or ignored only
// flushes the line being cooked, unless NOFLSH kept it.
func (m *Machine) cookLine(d *fileDesc, t *ttyState, fd uint64) (abort bool) {
	var line []byte
	disabled := func(idx int) bool { return t.cc[idx] == 0 }
	for d.pos < uint64(len(m.Stdin)) {
		raw := m.Stdin[d.pos]
		d.pos++
		b, ok := t.translateInput(raw)
		if !ok {
			continue
		}
		if m.flowChar(t, b) {
			continue
		}
		if sig, ok := t.signalChar(b); ok {
			abort, flushed := m.ttySignalChar(t, b, sig, fd)
			if abort {
				return true
			}
			if flushed {
				line = line[:0]
			}
			continue
		}
		switch {
		case !disabled(ccVEOF) && b == t.cc[ccVEOF]:
			if len(line) == 0 {
				t.eofPending = true
			}
			t.cooked = append(t.cooked, line...)
			return
		case b == '\n' || !disabled(ccVEOL) && b == t.cc[ccVEOL]:
			line = append(line, b)
			if t.lflag&(ttyECHO|ttyECHONL) != 0 {
				m.ttyEcho(t, '\n')
			}
			t.cooked = append(t.cooked, line...)
			return
		case !disabled(ccVERASE) && b == t.cc[ccVERASE]:
			if len(line) > 0 {
				line = line[:len(line)-1]
				m.ttyEchoErase(t, b)
			}
		case !disabled(ccVKILL) && b == t.cc[ccVKILL]:
			if t.lflag&ttyECHO != 0 {
				switch {
				case t.lflag&ttyECHOKE != 0:
					for range line {
						m.ttyEcho(t, '\b', ' ', '\b')
					}
				case t.lflag&ttyECHOK != 0:
					m.ttyEcho(t, '\n')
				default:
					m.ttyEchoChar(t, b)
				}
			}
			line = line[:0]
		case t.lflag&ttyIEXTEN != 0 && !disabled(ccVWERASE) && b == t.cc[ccVWERASE]:
			// Word erase: trailing blanks first, then the
			// word itself (a run of non-blanks).
			for len(line) > 0 && (line[len(line)-1] == ' ' || line[len(line)-1] == '\t') {
				line = line[:len(line)-1]
				m.ttyEchoErase(t, b)
			}
			for len(line) > 0 && line[len(line)-1] != ' ' && line[len(line)-1] != '\t' {
				line = line[:len(line)-1]
				m.ttyEchoErase(t, b)
			}
		default:
			line = append(line, b)
			m.ttyEchoChar(t, b)
		}
	}
	t.cooked = append(t.cooked, line...)
	return false
}
