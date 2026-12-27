package machine

import "crypto/rand"

// getrandom (asm-generic 278): getrandom(buf, buflen, flags).
//
// Until now this fell through to -ENOSYS. That matters beyond a
// guest calling getrandom(2) directly: musl's arc4random and the
// code behind several BusyBox applets draw their entropy here,
// and a program that is told ENOSYS either fails or falls back to
// weaker, predictable seeds. The host always has entropy, so the
// call is served in full from the host's cryptographic random
// source (crypto/rand: getrandom(2) / getentropy / BCrypt on the
// native hosts, crypto.getRandomValues under js/wasm).
//
// Flag values follow linux/random.h: GRND_NONBLOCK=0x1,
// GRND_RANDOM=0x2, GRND_INSECURE=0x4. The kernel's validation is
// followed exactly (verified against the host kernel): any bit
// outside those three is EINVAL, and GRND_RANDOM together with
// GRND_INSECURE is EINVAL — GRND_INSECURE asks for bytes without
// the blocking guarantee GRND_RANDOM's pool is about, so the
// combination is meaningless. A zero length is success and
// touches no memory, even at a bad address, once the flags are
// valid.
//
// The remaining flag distinctions are unobservable here: the
// host's entropy pool is always initialised by the time a guest
// runs, so GRND_NONBLOCK never has an EAGAIN to report and a
// blocking call never actually blocks, GRND_RANDOM has no
// separate /dev/random pool left on a modern kernel, and
// GRND_INSECURE still receives cryptographic bytes — a guest
// cannot tell better-than-promised bytes from the ones it asked
// for. Requests are served whole: crypto/rand either fills the
// buffer or fails, so there are no partial returns and no EINTR.

const (
	SysGetrandom = 278

	grndNonblock = 0x1
	grndRandom   = 0x2
	grndInsecure = 0x4
	grndAll      = grndNonblock | grndRandom | grndInsecure
)

// getrandom serves syscall 278: getrandom(buf, buflen, flags).
func (m *Machine) getrandom(buf, buflen, flags uint64) uint64 {
	if flags&^grndAll != 0 {
		return einval
	}
	if flags&(grndRandom|grndInsecure) == grndRandom|grndInsecure {
		return einval
	}
	if buflen == 0 {
		return 0
	}
	// A request that does not fit in guest memory is EFAULT
	// before any bytes are drawn, as the kernel's copy_to_user
	// would fault on the first page it could not write. Checking
	// the whole range up front also keeps a huge buflen from
	// allocating host memory the guest could never receive.
	if buf+buflen < buf || buf+buflen > m.Mem.Size() {
		return efault
	}
	b := make([]byte, buflen)
	if _, err := rand.Read(b); err != nil {
		// The host entropy source failed. There is no errno a
		// guest could act on for this; ENOSYS is what a kernel
		// without the call would say, and it never happens with
		// the Go runtime's sources in practice.
		return enosys
	}
	if err := m.Mem.WriteBytes(buf, b); err != nil {
		return efault
	}
	return buflen
}
