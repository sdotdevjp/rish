// Command rish runs RV64 Linux programs in a software-emulated
// RISC-V sandbox. With no argument it runs the built-in hello-world
// guest; with an argument it loads and runs that RISC-V ELF, following
// PT_INTERP for dynamically linked programs.
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/sdotdevjp/rish/internal/elf"
	"github.com/sdotdevjp/rish/internal/machine"
)

const (
	memSize  = 16 * 1024 * 1024
	maxSteps = 100_000_000
)

// Load biases for position-independent images. The main executable
// goes just above the low page (static executables live at their own
// addresses around there), and the interpreter goes higher, clear of
// both the executable and the mmap arena in the upper half of memory.
const (
	mainBase   = 0x10000
	interpBase = 0x200000
)

func main() {
	os.Exit(run())
}

// readInterp resolves a PT_INTERP path to the interpreter's bytes.
// With a guest root (--root), the interpreter path resolves inside
// the root. Otherwise it is looked up on the host: first at the
// exact path, then next to the program under the path's base name
// (e.g. ./ld-musl-riscv64.so.1).
func readInterp(m *machine.Machine, interp, progPath string) ([]byte, error) {
	if m.Root != "" {
		host, err := m.HostPath(interp)
		if err != nil {
			return nil, err
		}
		return os.ReadFile(host)
	}
	if b, err := os.ReadFile(interp); err == nil {
		return b, nil
	}
	alt := filepath.Join(filepath.Dir(progPath), filepath.Base(interp))
	if b, err := os.ReadFile(alt); err == nil {
		return b, nil
	}
	return nil, fmt.Errorf("cannot find interpreter %s (also tried %s)", interp, alt)
}

func run() int {
	m := machine.New(memSize, machine.CodeAddr)
	m.Trace = os.Getenv("RISH_TRACE") != ""
	// --root DIR runs the program inside a guest rootfs: the
	// program argument is then a guest path (e.g. /bin/sh) and
	// every guest path resolves under DIR. --tty makes the
	// standard descriptors a virtual terminal (see machine's
	// tty.go): it is an explicit claim by the caller that the
	// guest should see a terminal, so it is never the default.
	args := os.Args[1:]
	for len(args) > 0 {
		if len(args) >= 2 && args[0] == "--root" {
			root, err := filepath.Abs(args[1])
			if err != nil {
				fmt.Fprintf(os.Stderr, "rish: --root: %v\n", err)
				return 1
			}
			m.Root = root
			args = args[2:]
			continue
		}
		if args[0] == "--tty" {
			m.Terminal = true
			args = args[1:]
			continue
		}
		break
	}
	// Feed piped or redirected host stdin to the guest's fd 0. A
	// terminal is left alone so an interactive run never blocks
	// waiting for input the guest cannot use yet.
	if st, err := os.Stdin.Stat(); err == nil && st.Mode()&os.ModeCharDevice == 0 {
		if b, err := io.ReadAll(os.Stdin); err == nil {
			m.Stdin = b
		}
	}
	if len(args) > 0 {
		path := args[0]
		hostPath := path
		if m.Root != "" {
			resolved, err := m.HostPath(path)
			if err != nil {
				fmt.Fprintf(os.Stderr, "rish: cannot read %s: %v\n", path, err)
				return 1
			}
			hostPath = resolved
		}
		m.SelfPath = hostPath
		bytes, err := os.ReadFile(hostPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "rish: cannot read %s: %v\n", path, err)
			return 1
		}
		info, err := elf.LoadAt(m.Mem, bytes, mainBase)
		if err != nil {
			fmt.Fprintf(os.Stderr, "rish: %s: %v\n", path, err)
			return 1
		}
		entry := info.Entry
		var base uint64
		if info.Interp != "" {
			// Dynamic linking: load the interpreter at its own bias
			// and start execution there, like the kernel. The auxv
			// still describes the main executable; AT_BASE points at
			// the interpreter.
			interpBytes, err := readInterp(m, info.Interp, hostPath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "rish: %s: %v\n", path, err)
				return 1
			}
			interpInfo, err := elf.LoadAt(m.Mem, interpBytes, interpBase)
			if err != nil {
				fmt.Fprintf(os.Stderr, "rish: %s: %v\n", info.Interp, err)
				return 1
			}
			entry = interpInfo.Entry
			base = interpInfo.Base
		}
		m.CPU.PC = entry
		m.SetBrk(info.Brk)
		// The Linux initial stack: argc, argv, envp, auxv.
		sp, err := m.SetupStack(args, info.Phdr, info.Phnum, base, info.Entry)
		if err != nil {
			fmt.Fprintf(os.Stderr, "rish: %v\n", err)
			return 1
		}
		m.CPU.SetReg(2, sp)
	} else {
		if err := machine.LoadHello(m); err != nil {
			fmt.Fprintf(os.Stderr, "rish: %v\n", err)
			return 1
		}
	}

	if err := m.Run(maxSteps); err != nil {
		fmt.Fprintf(os.Stderr, "rish: %v\n", err)
		return 1
	}
	os.Stdout.Write(m.Output)
	if m.ExitCode != nil {
		return *m.ExitCode
	}
	return 1
}
