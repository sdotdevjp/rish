//go:build js

package machine

// There are no host sockets in a browser, so a socket descriptor
// can never exist; readiness is always none.
func (d *fileDesc) socketPollMask() uint16 { return 0 }
