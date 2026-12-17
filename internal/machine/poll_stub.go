//go:build js

package machine

// There are no host sockets on WebAssembly (socket syscalls return
// ENOSYS there), so a socket descriptor can never exist; readiness
// is always none.
func (d *fileDesc) socketPollMask() uint16 { return 0 }
