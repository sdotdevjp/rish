//go:build !linux && !android && !darwin && !ios

package machine

import (
	"os"
	"syscall"
	"time"
)

// hostStat is stat_linux.go's helper for the remaining hosts (the
// Web build): the js/wasm stat structure carries the same fields
// with flat second/nanosecond time pairs and signed device
// numbers.
func hostStat(info os.FileInfo) (statExtra, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return statExtra{}, false
	}
	return statExtra{
		dev:     uint64(st.Dev),
		ino:     st.Ino,
		rdev:    uint64(st.Rdev),
		nlink:   uint64(st.Nlink),
		blksize: int64(st.Blksize),
		blocks:  int64(st.Blocks),
		atime:   time.Unix(st.Atime, st.AtimeNsec),
		ctime:   time.Unix(st.Ctime, st.CtimeNsec),
	}, true
}
