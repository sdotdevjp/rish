//go:build !js

package machine

import (
	"syscall"
	"testing"
)

// The translation layer must present the guest's Linux numbers on
// every native host: on Linux it is the identity, on Darwin it
// maps to the BSD numbers. These assertions are written against
// the host's own constants, so they hold on both.

func TestHostFamilyTranslation(t *testing.T) {
	for guest, want := range map[int]int{
		afUnix:  syscall.AF_UNIX,
		afInet:  syscall.AF_INET,
		afInet6: syscall.AF_INET6,
	} {
		got, ok := hostFamily(guest)
		if !ok || got != want {
			t.Errorf("hostFamily(%d) = %d, %v; want %d, true", guest, got, ok, want)
		}
	}
	if _, ok := hostFamily(99); ok {
		t.Error("hostFamily(99) ok, want refused")
	}
}

func TestHostSockoptTranslation(t *testing.T) {
	level, opt, ok := hostSockopt(1, 2) // SOL_SOCKET / SO_REUSEADDR
	if !ok || level != syscall.SOL_SOCKET || opt != syscall.SO_REUSEADDR {
		t.Errorf("hostSockopt(SOL_SOCKET, SO_REUSEADDR) = %d, %d, %v", level, opt, ok)
	}
	level, opt, ok = hostSockopt(1, 4) // SOL_SOCKET / SO_ERROR
	if !ok || level != syscall.SOL_SOCKET || opt != syscall.SO_ERROR {
		t.Errorf("hostSockopt(SOL_SOCKET, SO_ERROR) = %d, %d, %v", level, opt, ok)
	}
	level, opt, ok = hostSockopt(6, 1) // IPPROTO_TCP / TCP_NODELAY
	if !ok || level != syscall.IPPROTO_TCP || opt != syscall.TCP_NODELAY {
		t.Errorf("hostSockopt(IPPROTO_TCP, TCP_NODELAY) = %d, %d, %v", level, opt, ok)
	}
}

func TestHostMsgFlagsTranslation(t *testing.T) {
	if got := hostMsgFlags(0x40); got != syscall.MSG_DONTWAIT { // MSG_DONTWAIT
		t.Errorf("hostMsgFlags(MSG_DONTWAIT) = %#x, want %#x", got, syscall.MSG_DONTWAIT)
	}
	if got := hostMsgFlags(0x2); got != syscall.MSG_PEEK {
		t.Errorf("hostMsgFlags(MSG_PEEK) = %#x, want %#x", got, syscall.MSG_PEEK)
	}
	if got := hostMsgFlags(0x100); got != syscall.MSG_WAITALL {
		t.Errorf("hostMsgFlags(MSG_WAITALL) = %#x, want %#x", got, syscall.MSG_WAITALL)
	}
}

// Socket errors reach the guest as Linux errno numbers on every
// host: EAGAIN is 11 and EADDRINUSE is 98 in the guest ABI.
func TestSockErrnoRetIsGuestNumber(t *testing.T) {
	if got := sockErrnoRet(syscall.EAGAIN); got != ^uint64(10) {
		t.Errorf("sockErrnoRet(EAGAIN) = %#x, want -11", got)
	}
	if got := sockErrnoRet(syscall.EADDRINUSE); got != ^uint64(97) {
		t.Errorf("sockErrnoRet(EADDRINUSE) = %#x, want -98", got)
	}
	if got := sockErrnoRet(syscall.ECONNREFUSED); got != ^uint64(110) {
		t.Errorf("sockErrnoRet(ECONNREFUSED) = %#x, want -111", got)
	}
}
