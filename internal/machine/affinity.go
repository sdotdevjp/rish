package machine

import "encoding/binary"

// CPU affinity syscalls, following the RISC-V (asm-generic) ABI:
// sched_setaffinity=122, sched_getaffinity=123.
//
// Until now both fell through to -ENOSYS, which is what made
// BusyBox `nproc` fail with "can't get pid 0's affinity: Function
// not implemented": musl's sched_getaffinity is the first thing
// nproc asks, before any fallback to sysconf or /sys.
//
// The guest has exactly one CPU — rish executes one process on one
// emulated processor — so the affinity mask has a single possible
// bit, CPU 0, and the process starts with it set. The kernel's
// cpumask is one 64-bit word here (cpumaskSize bytes), and the
// calls follow the kernel's rules around it, as measured against a
// host kernel:
//
//   - pid 0 names the caller; the caller's own pid works too. Any
//     other pid names no running process: ESRCH.
//   - getaffinity with a cpusetsize smaller than the cpumask is
//     EINVAL. On success it writes exactly cpumaskSize bytes (the
//     rest of the caller's buffer is left alone) and returns
//     cpumaskSize — the raw syscall's return value, which libc
//     wrappers turn into 0 and use to zero the remainder of a
//     larger user cpu_set_t.
//   - setaffinity reads up to cpumaskSize bytes (a shorter buffer
//     reads as zero past its end, as the kernel's copy does). A
//     mask with no usable CPU in it — empty, or naming only CPUs
//     the guest does not have — is EINVAL. On success the stored
//     mask is the requested one cut down to the CPUs that exist,
//     which here can only ever leave CPU 0.
//
// A forked child inherits the mask; clone saves and restores the
// parent's around the child (see proc.go), and execve leaves it
// alone, as on Linux.

// cpumaskSize is the size in bytes of the guest kernel's cpumask:
// one 64-bit word, holding up to 64 CPUs of which only CPU 0
// exists.
const cpumaskSize = 8

// affinityMask returns the process's stored affinity mask,
// initialising it to CPU 0 on first use.
func (m *Machine) affinityMask() uint64 {
	if m.affinity == 0 {
		m.affinity = 1
	}
	return m.affinity
}

// affinityPidOK reports whether pid may name the caller: 0 or the
// caller's own pid. Anything else is a process that does not exist
// here.
func (m *Machine) affinityPidOK(pid uint64) bool {
	m.pidVal()
	return pid == 0 || pid == m.pid
}

// schedGetaffinity serves sched_getaffinity(pid, cpusetsize, mask).
func (m *Machine) schedGetaffinity(pid, cpusetsize, maskAddr uint64) uint64 {
	if !m.affinityPidOK(pid) {
		return esrch
	}
	if cpusetsize < cpumaskSize {
		return einval
	}
	var buf [cpumaskSize]byte
	binary.LittleEndian.PutUint64(buf[:], m.affinityMask())
	if err := m.Mem.WriteBytes(maskAddr, buf[:]); err != nil {
		return efault
	}
	return cpumaskSize
}

// schedSetaffinity serves sched_setaffinity(pid, cpusetsize, mask).
func (m *Machine) schedSetaffinity(pid, cpusetsize, maskAddr uint64) uint64 {
	if !m.affinityPidOK(pid) {
		return esrch
	}
	if cpusetsize == 0 {
		return einval
	}
	n := cpusetsize
	if n > cpumaskSize {
		n = cpumaskSize
	}
	buf := make([]byte, n)
	if err := m.Mem.ReadBytes(maskAddr, buf); err != nil {
		return efault
	}
	var requested uint64
	for i, b := range buf {
		requested |= uint64(b) << (8 * i)
	}
	// Only CPU 0 exists, so the only mask that can take effect is
	// the one that includes it; anything else leaves no CPU to run
	// on, which the kernel answers with EINVAL.
	if requested&1 == 0 {
		return einval
	}
	m.affinity = 1
	return 0
}
