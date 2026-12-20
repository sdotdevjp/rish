//go:build linux || android

package machine

import (
	"os"
	"syscall"
	"time"
)

// statAtime reads the access time from a Linux stat structure,
// whose timespec field is named Atim.
func statAtime(info os.FileInfo) (time.Time, bool) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return time.Unix(st.Atim.Sec, st.Atim.Nsec), true
	}
	return time.Time{}, false
}
