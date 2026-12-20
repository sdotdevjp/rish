//go:build js

package machine

import "syscall"

// accessHost has no host call behind this build: the Web sandbox
// has no host filesystem to check.
func accessHost(path string, mode uint32) error {
	return syscall.ENOSYS
}
