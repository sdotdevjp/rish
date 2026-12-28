//go:build darwin || ios

package machine

import (
	"os"
	"syscall"
	"time"
)

// hostStat is stat_linux.go's helper for Darwin hosts, whose stat
// structure names the timespec fields Atimespec/Ctimespec and
// carries the device numbers in narrower fields.
func hostStat(info os.FileInfo) (statExtra, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return statExtra{}, false
	}
	return statExtra{
		dev:     uint64(uint32(st.Dev)),
		ino:     st.Ino,
		rdev:    uint64(uint32(st.Rdev)),
		nlink:   uint64(st.Nlink),
		blksize: int64(st.Blksize),
		blocks:  st.Blocks,
		atime:   time.Unix(st.Atimespec.Sec, st.Atimespec.Nsec),
		ctime:   time.Unix(st.Ctimespec.Sec, st.Ctimespec.Nsec),
	}, true
}
