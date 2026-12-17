// Package runner is the shared front-end core for hosts that have
// no command line: the Web (Wasm) front-end and the mobile binding
// both run guest programs through here, so the run logic exists
// once instead of once per front-end.
//
// The policy is the one those hosts can serve: the built-in hello
// world, and statically linked ELF programs supplied as bytes,
// with the guest's stdin as a caller string and its output
// captured. Dynamically linked programs are refused — a browser
// tab and a mobile app sandbox give this code no filesystem to
// look the interpreter up in. Guest file access still goes to the
// host filesystem where the platform has one (on Web there is
// none, so files fail as missing), and socket support depends on
// the platform's machine build.
package runner

import (
	"fmt"

	"github.com/sdotdevjp/rish/internal/elf"
	"github.com/sdotdevjp/rish/internal/machine"
)

const (
	memSize  = 16 * 1024 * 1024
	maxSteps = 100_000_000
	mainBase = 0x10000
)

// RunHello runs the built-in hello-world guest and returns its
// captured output and exit code.
func RunHello() (string, int, error) {
	m := machine.New(memSize, machine.CodeAddr)
	if err := machine.LoadHello(m); err != nil {
		return "", 1, err
	}
	return finish(m)
}

// RunELF loads and runs a statically linked RISC-V ELF program
// given as bytes. argv is the guest's full argument vector
// (argv[0] first) and stdin becomes the guest's standard input.
func RunELF(prog []byte, argv []string, stdin string) (string, int, error) {
	m := machine.New(memSize, machine.CodeAddr)
	m.Stdin = []byte(stdin)
	info, err := elf.LoadAt(m.Mem, prog, mainBase)
	if err != nil {
		return "", 1, err
	}
	if info.Interp != "" {
		return "", 1, fmt.Errorf("dynamically linked executables are not supported in this front-end yet (interpreter: %s)", info.Interp)
	}
	m.CPU.PC = info.Entry
	m.SetBrk(info.Brk)
	sp, err := m.SetupStack(argv, info.Phdr, info.Phnum, 0, info.Entry)
	if err != nil {
		return "", 1, err
	}
	m.CPU.SetReg(2, sp)
	return finish(m)
}

func finish(m *machine.Machine) (string, int, error) {
	if err := m.Run(maxSteps); err != nil {
		return string(m.Output), 1, err
	}
	if m.ExitCode != nil {
		return string(m.Output), *m.ExitCode, nil
	}
	return string(m.Output), 1, nil
}
