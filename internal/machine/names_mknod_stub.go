//go:build !linux && !android && !darwin && !ios

package machine

// mknodSpecial has no host call behind this build: the Web sandbox
// has no host filesystem to create a FIFO or socket node on.
func mknodSpecial(path string, mode uint64) uint64 { return eopnotsupp }
