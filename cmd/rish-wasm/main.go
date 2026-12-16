//go:build js && wasm

// Command rish-wasm is the Web front-end for rish: it runs the
// built-in hello-world guest and statically linked RISC-V ELF
// programs entirely in the browser, exposing two JavaScript
// functions (see web/index.html):
//
//	rishHello()                 -> {output, exitCode}
//	rishRunELF(bytes, name)     -> {output, exitCode, error}
//
// Dynamically linked programs are refused for now: a browser tab
// has no filesystem to look the interpreter up in. Guest file and
// socket syscalls likewise have no host behind them here — files
// fail as missing and sockets return ENOSYS — so the front-end
// serves programs that compute and print, which is what a first
// Web target needs.
package main

import (
	"fmt"
	"syscall/js"

	"github.com/sdotdevjp/rish/internal/elf"
	"github.com/sdotdevjp/rish/internal/machine"
)

const (
	memSize  = 16 * 1024 * 1024
	maxSteps = 100_000_000
	mainBase = 0x10000
)

func runHello() (string, int) {
	m := machine.New(memSize, machine.CodeAddr)
	if err := machine.LoadHello(m); err != nil {
		return err.Error(), 1
	}
	if err := m.Run(maxSteps); err != nil {
		return string(m.Output) + err.Error(), 1
	}
	if m.ExitCode != nil {
		return string(m.Output), *m.ExitCode
	}
	return string(m.Output), 1
}

func runELF(prog []byte, argv []string, stdin string) (string, int, error) {
	m := machine.New(memSize, machine.CodeAddr)
	m.Stdin = []byte(stdin)
	info, err := elf.LoadAt(m.Mem, prog, mainBase)
	if err != nil {
		return "", 1, err
	}
	if info.Interp != "" {
		return "", 1, fmt.Errorf("dynamically linked executables are not supported in the web front-end yet (interpreter: %s)", info.Interp)
	}
	m.CPU.PC = info.Entry
	m.SetBrk(info.Brk)
	sp, err := m.SetupStack(argv, info.Phdr, info.Phnum, 0, info.Entry)
	if err != nil {
		return "", 1, err
	}
	m.CPU.SetReg(2, sp)
	if err := m.Run(maxSteps); err != nil {
		return string(m.Output), 1, err
	}
	if m.ExitCode != nil {
		return string(m.Output), *m.ExitCode, nil
	}
	return string(m.Output), 1, nil
}

func result(output string, code int, err error) map[string]any {
	errStr := ""
	if err != nil {
		errStr = err.Error()
	}
	return map[string]any{"output": output, "exitCode": code, "error": errStr}
}

func main() {
	js.Global().Set("rishHello", js.FuncOf(func(this js.Value, args []js.Value) any {
		out, code := runHello()
		return result(out, code, nil)
	}))
	js.Global().Set("rishRunELF", js.FuncOf(func(this js.Value, args []js.Value) any {
		if len(args) < 1 {
			return result("", 1, fmt.Errorf("rishRunELF: missing program bytes"))
		}
		prog := make([]byte, args[0].Length())
		js.CopyBytesToGo(prog, args[0])
		name := "program"
		stdin := ""
		if len(args) > 1 && args[1].Type() == js.TypeString {
			name = args[1].String()
		}
		if len(args) > 2 && args[2].Type() == js.TypeString {
			stdin = args[2].String()
		}
		out, code, err := runELF(prog, []string{name}, stdin)
		return result(out, code, err)
	}))
	// Keep the Go runtime alive so the callbacks above stay usable.
	select {}
}
