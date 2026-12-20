//go:build !linux && !android && !darwin && !ios

package machine

import "time"

// lutimens has no host call behind this build: the Web sandbox has
// no host filesystem, so no symlink descriptor can exist either.
func lutimens(path string, atime, mtime time.Time) uint64 { return enosys }
