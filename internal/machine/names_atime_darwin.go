//go:build darwin || ios

package machine

import (
	"os"
	"syscall"
	"time"
)

// statAtime reads the access time from a Darwin stat structure,
// whose timespec field is named Atimespec.
func statAtime(info os.FileInfo) (time.Time, bool) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return time.Unix(st.Atimespec.Sec, st.Atimespec.Nsec), true
	}
	return time.Time{}, false
}
