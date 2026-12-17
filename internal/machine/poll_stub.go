//go:build js || ios

package machine

// There are no host sockets in this build (socket syscalls return
// ENOSYS there), so a socket descriptor can never exist; readiness
// is always none.
func (d *fileDesc) socketPollMask() uint16 { return 0 }
