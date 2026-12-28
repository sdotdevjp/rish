//go:build linux || android

package machine

import (
	"os"
	"syscall"
	"time"
)

// hostStat reads the fields of the host's stat structure that the
// guest's struct stat also carries: device, inode, device number
// for special files, link count, block size and count, and the
// access and status-change times the FileInfo interface does not
// expose. ok is false when info carries no host stat structure
// (the synthetic standard-stream, pipe and socket infos), in which
// case the caller keeps its defaults.
func hostStat(info os.FileInfo) (statExtra, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return statExtra{}, false
	}
	return statExtra{
		dev:     st.Dev,
		ino:     st.Ino,
		rdev:    st.Rdev,
		nlink:   uint64(st.Nlink),
		blksize: int64(st.Blksize),
		blocks:  st.Blocks,
		atime:   time.Unix(st.Atim.Sec, st.Atim.Nsec),
		ctime:   time.Unix(st.Ctim.Sec, st.Ctim.Nsec),
	}, true
}
