//go:build linux || android || darwin || ios

package machine

import "syscall"

// mknodSpecial creates a FIFO or a socket node through the host's
// mknod. The guest's dev argument is never passed on: it is only
// meaningful for device nodes, which mknodat refuses before this
// point, and the host's dev_t encoding is not the guest's anyway.
func mknodSpecial(path string, mode uint64) uint64 {
	if err := syscall.Mknod(path, uint32(mode), 0); err != nil {
		return errnoRet(err)
	}
	return 0
}
