//go:build darwin || ios

package machine

import (
	"os"
	"syscall"
)

// hostStatfsPath is statfs.go's helper on Darwin hosts, whose
// statfs structure differs from the guest's: it carries no
// f_namelen or f_frsize. The name length is reported as 255
// (MAXNAMLEN, the limit Darwin file systems honour in practice)
// and the fragment size as the block size, which is what Darwin
// file systems use as their fundamental block size anyway.
func hostStatfsPath(path string) (statfsData, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(path, &s); err != nil {
		return statfsData{}, err
	}
	return statfsFromHost(&s), nil
}

// hostStatfsFd is hostStatfsPath for an open host file.
func hostStatfsFd(f *os.File) (statfsData, error) {
	var s syscall.Statfs_t
	if err := syscall.Fstatfs(int(f.Fd()), &s); err != nil {
		return statfsData{}, err
	}
	return statfsFromHost(&s), nil
}

func statfsFromHost(s *syscall.Statfs_t) statfsData {
	return statfsData{
		typ:     uint64(s.Type),
		bsize:   uint64(s.Bsize),
		blocks:  s.Blocks,
		bfree:   s.Bfree,
		bavail:  s.Bavail,
		files:   s.Files,
		ffree:   s.Ffree,
		fsid:    s.Fsid.Val,
		namelen: 255,
		frsize:  uint64(s.Bsize),
		flags:   uint64(s.Flags),
	}
}
