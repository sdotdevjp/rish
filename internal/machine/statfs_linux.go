//go:build linux || android

package machine

import (
	"os"
	"syscall"
)

// hostStatfsPath is statfs.go's helper on Linux hosts (Android
// shares the guest's ABI): the Go standard library's Statfs_t
// has exactly the asm-generic 64-bit field layout the guest
// expects, so the translation is a field-by-field copy.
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
		fsid:    s.Fsid.X__val,
		namelen: uint64(s.Namelen),
		frsize:  uint64(s.Frsize),
		flags:   uint64(s.Flags),
	}
}
