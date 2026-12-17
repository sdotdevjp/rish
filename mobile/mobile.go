// Package mobile is the Android and iOS front-end binding for
// rish, written for gomobile bind: every exported signature uses
// only the types gobind supports (strings, byte slices, and a
// pointer to an exported struct), so the package can be bound
// into an AAR for Android or an XCFramework for iOS unchanged.
//
// Building the binding itself needs gomobile and the platform
// SDKs:
//
//	gomobile bind -target=android ./mobile
//	gomobile bind -target=ios ./mobile
//
// The package itself is plain Go and cross-compiles with the
// standard toolchain, which is how it is verified here:
//
//	CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build ./mobile
//	CGO_ENABLED=0 GOOS=ios GOARCH=arm64 go build ./mobile
//
// What runs is the shared front-end core (internal/runner): the
// built-in hello world and statically linked ELF programs given
// as bytes, with output captured. Runs are synchronous and can
// take a while for large programs — call from a background
// thread, never the UI thread. Platform limits differ: Android
// guests get the full host-backed machine, including sockets;
// iOS guests get no sockets yet (the socket syscalls return
// ENOSYS, as on Web), because the host socket layer is written
// against the Linux syscall ABI that Android shares and Darwin
// does not.
package mobile

import "github.com/sdotdevjp/rish/internal/runner"

// Result is the outcome of one guest run. Error is empty when the
// guest ran, even if it exited with a nonzero code; it describes
// why the run itself failed (a bad ELF image, a refused
// dynamically linked program, an emulation error) otherwise, and
// Output may still hold what the guest printed before failing.
type Result struct {
	Output   string
	ExitCode int
	Error    string
}

func wrap(out string, code int, err error) *Result {
	r := &Result{Output: out, ExitCode: code}
	if err != nil {
		r.Error = err.Error()
	}
	return r
}

// RunHello runs the built-in hello-world guest.
func RunHello() *Result {
	return wrap(runner.RunHello())
}

// RunELF loads and runs a statically linked RISC-V ELF program
// given as bytes. name becomes the guest's argv[0]; stdin becomes
// its standard input. The prog slice is only borrowed for the
// duration of the call.
func RunELF(prog []byte, name, stdin string) *Result {
	if name == "" {
		name = "program"
	}
	return wrap(runner.RunELF(prog, []string{name}, stdin))
}
