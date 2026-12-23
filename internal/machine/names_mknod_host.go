//go:build linux || android || darwin || ios

package machine

import (
	"os"
	"syscall"
)

// mknodSpecial creates a FIFO or a socket node through the host's
// mknod. The guest's dev argument is never passed on: it is only
// meaningful for device nodes, which mknodat refuses before this
// point, and the host's dev_t encoding is not the guest's anyway.
// mode arrives with the guest's umask already applied to its
// permission bits; the chmod after creation undoes the host
// process's own umask, as in openat.
func mknodSpecial(path string, mode uint64) uint64 {
	if err := syscall.Mknod(path, uint32(mode), 0); err != nil {
		return errnoRet(err)
	}
	if err := os.Chmod(path, os.FileMode(mode&0o7777)); err != nil {
		return errnoRet(err)
	}
	return 0
}
