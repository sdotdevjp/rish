//go:build !js

package machine

import "syscall"

// hostNoFollow is the host flag for O_NOFOLLOW, or 0 where the
// host has none.
const hostNoFollow = syscall.O_NOFOLLOW
