//go:build !linux && !android && !darwin && !ios

package machine

import (
	"os"
	"time"
)

// statAtime has no stat structure to read on this host (the Web
// build has no host filesystem at all), so the caller falls back
// to the modification time.
func statAtime(info os.FileInfo) (time.Time, bool) {
	return time.Time{}, false
}
