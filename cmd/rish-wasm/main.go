//go:build js && wasm

// Command rish-wasm is the Web front-end for rish: it runs the
// built-in hello-world guest and statically linked RISC-V ELF
// programs entirely in the browser, exposing two JavaScript
// functions (see web/index.html):
//
//	rishHello()                 -> {output, exitCode}
//	rishRunELF(bytes, name)     -> {output, exitCode, error}
//
// The run logic itself lives in internal/runner, shared with the
// mobile front-end. Dynamically linked programs are refused
// there: a browser tab has no filesystem to look the interpreter
// up in. Guest file and socket syscalls likewise have no host
// behind them here — files fail as missing and sockets return
// ENOSYS — so the front-end serves programs that compute and
// print, which is what a first Web target needs.
package main

import (
	"fmt"
	"syscall/js"

	"github.com/sdotdevjp/rish/internal/runner"
)

func result(output string, code int, err error) map[string]any {
	errStr := ""
	if err != nil {
		errStr = err.Error()
	}
	return map[string]any{"output": output, "exitCode": code, "error": errStr}
}

func main() {
	js.Global().Set("rishHello", js.FuncOf(func(this js.Value, args []js.Value) any {
		out, code, err := runner.RunHello()
		return result(out, code, err)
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
		out, code, err := runner.RunELF(prog, []string{name}, stdin)
		return result(out, code, err)
	}))
	// Keep the Go runtime alive so the callbacks above stay usable.
	select {}
}
