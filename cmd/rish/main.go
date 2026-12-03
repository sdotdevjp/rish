// Command rish runs RV64 Linux programs in a software-emulated
// RISC-V sandbox. With no argument it runs the built-in hello-world
// guest; with an argument it loads and runs that static RISC-V ELF.
package main

import (
	"fmt"
	"os"

	"github.com/sdotdevjp/rish/internal/elf"
	"github.com/sdotdevjp/rish/internal/machine"
)

const (
	memSize  = 16 * 1024 * 1024
	maxSteps = 100_000_000
)

func main() {
	os.Exit(run())
}

func run() int {
	m := machine.New(memSize, machine.CodeAddr)
	if len(os.Args) > 1 {
		path := os.Args[1]
		bytes, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "rish: cannot read %s: %v\n", path, err)
			return 1
		}
		info, err := elf.Load(m.Mem, bytes)
		if err != nil {
			fmt.Fprintf(os.Stderr, "rish: %s: %v\n", path, err)
			return 1
		}
		m.CPU.PC = info.Entry
		m.SetBrk(info.Brk)
		// The Linux initial stack: argc, argv, envp, auxv.
		sp, err := m.SetupStack(os.Args[1:], info.Phdr, info.Phnum)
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
