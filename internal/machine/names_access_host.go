//go:build !js

package machine

import "syscall"

// accessHost is the host access(2) check behind faccessat.
func accessHost(path string, mode uint32) error {
	return syscall.Access(path, mode)
}
