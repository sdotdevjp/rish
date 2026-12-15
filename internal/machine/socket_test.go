package machine

import (
	"encoding/binary"
	"testing"
)

// writeSockaddrIn writes a sockaddr_in for ip:port at guest addr.
func writeSockaddrIn(t *testing.T, m *Machine, addr uint64, ip [4]byte, port uint16) {
	t.Helper()
	b := make([]byte, 16)
	binary.LittleEndian.PutUint16(b[0:], afInet)
	binary.BigEndian.PutUint16(b[2:], port)
	copy(b[4:8], ip[:])
	if err := m.Mem.WriteBytes(addr, b); err != nil {
		t.Fatal(err)
	}
}

// socknamePort returns the port getsockname reports for fd.
func socknamePort(t *testing.T, m *Machine, fd, addr, lenAddr uint64) uint16 {
	t.Helper()
	if err := m.Mem.WriteUint32(lenAddr, 16); err != nil {
		t.Fatal(err)
	}
	if ret := m.sockname(fd, addr, lenAddr, false); ret != 0 {
		t.Fatalf("getsockname = %#x, want 0", ret)
	}
	n, err := m.Mem.ReadUint32(lenAddr)
	if err != nil {
		t.Fatal(err)
	}
	if n != 16 {
		t.Fatalf("getsockname len = %d, want 16", n)
	}
	b := make([]byte, 16)
	if err := m.Mem.ReadBytes(addr, b); err != nil {
		t.Fatal(err)
	}
	if fam := binary.LittleEndian.Uint16(b); fam != afInet {
		t.Fatalf("getsockname family = %d, want AF_INET", fam)
	}
	if string(b[4:8]) != string([]byte{127, 0, 0, 1}) {
		t.Fatalf("getsockname addr = %v, want 127.0.0.1", b[4:8])
	}
	return binary.BigEndian.Uint16(b[2:])
}

var loopback = [4]byte{127, 0, 0, 1}

func TestTCPLoopbackInOneProcess(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const (
		addrAt    = 0x3000
		nameAt    = 0x3100
		lenAt     = 0x3180
		dataAt    = 0x3200
		peerAt    = 0x3300
		peerLenAt = 0x3380
	)
	srv := m.socket(afInet, sockStream, 0)
	if srv >= 1<<63 {
		t.Fatalf("socket = %#x, want a descriptor", srv)
	}
	writeSockaddrIn(t, m, addrAt, loopback, 0)
	if ret := m.bind(srv, addrAt, 16); ret != 0 {
		t.Fatalf("bind = %#x, want 0", ret)
	}
	if ret := m.listen(srv, 5); ret != 0 {
		t.Fatalf("listen = %#x, want 0", ret)
	}
	port := socknamePort(t, m, srv, nameAt, lenAt)
	if port == 0 {
		t.Fatal("getsockname port = 0, want the ephemeral port")
	}

	// The kernel completes the handshake into the backlog, so
	// connect succeeds before accept is called.
	cli := m.socket(afInet, sockStream, 0)
	writeSockaddrIn(t, m, addrAt, loopback, port)
	if ret := m.connect(cli, addrAt, 16); ret != 0 {
		t.Fatalf("connect = %#x, want 0", ret)
	}
	if err := m.Mem.WriteUint32(lenAt, 16); err != nil {
		t.Fatal(err)
	}
	acc := m.accept4(srv, nameAt, lenAt, 0)
	if acc >= 1<<63 {
		t.Fatalf("accept = %#x, want a descriptor", acc)
	}
	// The accepted peer is the client: its port is the client's
	// own ephemeral port, not the listener's.
	peerPort := socknamePort(t, m, cli, peerAt, peerLenAt)
	accPeer := func() uint16 {
		if err := m.Mem.WriteUint32(peerLenAt, 16); err != nil {
			t.Fatal(err)
		}
		if ret := m.sockname(acc, peerAt, peerLenAt, true); ret != 0 {
			t.Fatalf("getpeername = %#x, want 0", ret)
		}
		b := make([]byte, 4)
		if err := m.Mem.ReadBytes(peerAt, b); err != nil {
			t.Fatal(err)
		}
		return binary.BigEndian.Uint16(b[2:])
	}()
	if accPeer != peerPort {
		t.Errorf("accepted peer port = %d, want client port %d", accPeer, peerPort)
	}

	// ping / pong through write and read on both ends.
	if err := m.Mem.WriteBytes(dataAt, []byte("ping")); err != nil {
		t.Fatal(err)
	}
	if n := m.writeFd(cli, dataAt, 4); n != 4 {
		t.Fatalf("client write = %d, want 4", n)
	}
	buf := make([]byte, 4)
	if n := m.readFd(acc, dataAt, 4); n != 4 {
		t.Fatalf("server read = %d, want 4", n)
	}
	if err := m.Mem.ReadBytes(dataAt, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "ping" {
		t.Fatalf("server read %q, want ping", buf)
	}
	if err := m.Mem.WriteBytes(dataAt, []byte("pong")); err != nil {
		t.Fatal(err)
	}
	if n := m.sendto(acc, dataAt, 4, 0, 0, 0); n != 4 {
		t.Fatalf("server send = %d, want 4", n)
	}
	if n := m.recvfrom(cli, dataAt, 4, 0, 0, 0); n != 4 {
		t.Fatalf("client recv = %d, want 4", n)
	}
	if err := m.Mem.ReadBytes(dataAt, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "pong" {
		t.Fatalf("client read %q, want pong", buf)
	}
}

// writeSockaddrUn writes a sockaddr_un for path at guest addr and
// returns its length.
func writeSockaddrUn(t *testing.T, m *Machine, addr uint64, path string) uint64 {
	t.Helper()
	b := make([]byte, 2+len(path)+1)
	binary.LittleEndian.PutUint16(b[0:], afUnix)
	copy(b[2:], path)
	if err := m.Mem.WriteBytes(addr, b); err != nil {
		t.Fatal(err)
	}
	return uint64(len(b))
}

func TestUDPSendtoRecvfrom(t *testing.T) {
	// Datagrams are exercised over AF_UNIX: this sandbox blocks
	// UDP over IP with EPERM even on loopback (verified with a
	// host program), so an IP datagram test cannot run here. The
	// guest-side sendto/recvfrom paths are the same.
	m := New(0x10000, CodeAddr)
	const (
		addrAt = 0x3000
		dataAt = 0x3200
		srcAt  = 0x3300
		srcLen = 0x3480
	)
	dir := t.TempDir()
	rxPath, txPath := dir+"/rx.sock", dir+"/tx.sock"
	rx := m.socket(afUnix, sockDgram, 0)
	n := writeSockaddrUn(t, m, addrAt, rxPath)
	if ret := m.bind(rx, addrAt, n); ret != 0 {
		t.Fatalf("bind = %#x, want 0", ret)
	}
	tx := m.socket(afUnix, sockDgram, 0)
	n = writeSockaddrUn(t, m, addrAt, txPath)
	if ret := m.bind(tx, addrAt, n); ret != 0 {
		t.Fatalf("bind tx = %#x, want 0", ret)
	}
	if err := m.Mem.WriteBytes(dataAt, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	n = writeSockaddrUn(t, m, addrAt, rxPath)
	if got := m.sendto(tx, dataAt, 5, 0, addrAt, n); got != 5 {
		t.Fatalf("sendto = %d, want 5", got)
	}
	if err := m.Mem.WriteUint32(srcLen, 128); err != nil {
		t.Fatal(err)
	}
	if got := m.recvfrom(rx, dataAt, 5, 0, srcAt, srcLen); got != 5 {
		t.Fatalf("recvfrom = %d, want 5", got)
	}
	buf := make([]byte, 5)
	if err := m.Mem.ReadBytes(dataAt, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "hello" {
		t.Fatalf("recvfrom got %q, want hello", buf)
	}
	// The source address is the sender's socket path.
	b := make([]byte, 128)
	if err := m.Mem.ReadBytes(srcAt, b); err != nil {
		t.Fatal(err)
	}
	if fam := binary.LittleEndian.Uint16(b); fam != afUnix {
		t.Fatalf("source family = %d, want AF_UNIX", fam)
	}
	end := 2
	for end < len(b) && b[end] != 0 {
		end++
	}
	if string(b[2:end]) != txPath {
		t.Errorf("recvfrom source = %q, want %q", b[2:end], txPath)
	}
}

func TestIPUDPSendtoRecvfrom(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const (
		addrAt = 0x3000
		nameAt = 0x3100
		lenAt  = 0x3180
		dataAt = 0x3200
		srcAt  = 0x3300
		srcLen = 0x3380
	)
	rx := m.socket(afInet, sockDgram, 0)
	writeSockaddrIn(t, m, addrAt, loopback, 0)
	if ret := m.bind(rx, addrAt, 16); ret != 0 {
		t.Fatalf("bind = %#x, want 0", ret)
	}
	port := socknamePort(t, m, rx, nameAt, lenAt)
	tx := m.socket(afInet, sockDgram, 0)
	if err := m.Mem.WriteBytes(dataAt, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	writeSockaddrIn(t, m, addrAt, loopback, port)
	got := m.sendto(tx, dataAt, 5, 0, addrAt, 16)
	if got == ^uint64(0) { // -EPERM: the sandbox blocks UDP over IP
		t.Skip("sandbox blocks UDP over IP with EPERM, even on loopback")
	}
	if got != 5 {
		t.Fatalf("sendto = %d, want 5", got)
	}
	if err := m.Mem.WriteUint32(srcLen, 16); err != nil {
		t.Fatal(err)
	}
	if got := m.recvfrom(rx, dataAt, 5, 0, srcAt, srcLen); got != 5 {
		t.Fatalf("recvfrom = %d, want 5", got)
	}
	buf := make([]byte, 5)
	if err := m.Mem.ReadBytes(dataAt, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "hello" {
		t.Fatalf("recvfrom got %q, want hello", buf)
	}
	// The source is the sender's ephemeral port.
	txPort := socknamePort(t, m, tx, nameAt, lenAt)
	b := make([]byte, 16)
	if err := m.Mem.ReadBytes(srcAt, b); err != nil {
		t.Fatal(err)
	}
	if got := binary.BigEndian.Uint16(b[2:]); got != txPort {
		t.Errorf("recvfrom source port = %d, want %d", got, txPort)
	}
}

func TestSocketpairIsBidirectional(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const (
		svAt   = 0x3000
		dataAt = 0x3200
	)
	if ret := m.socketpair(afUnix, sockStream, 0, svAt); ret != 0 {
		t.Fatalf("socketpair = %#x, want 0", ret)
	}
	raw, err := m.Mem.ReadUint64(svAt)
	if err != nil {
		t.Fatal(err)
	}
	a := uint64(uint32(raw))
	b := uint64(uint32(raw >> 32))
	if err := m.Mem.WriteBytes(dataAt, []byte("ab")); err != nil {
		t.Fatal(err)
	}
	if n := m.writeFd(a, dataAt, 2); n != 2 {
		t.Fatalf("write a = %d, want 2", n)
	}
	if n := m.readFd(b, dataAt, 2); n != 2 {
		t.Fatalf("read b = %d, want 2", n)
	}
	if err := m.Mem.WriteBytes(dataAt, []byte("cd")); err != nil {
		t.Fatal(err)
	}
	if n := m.writeFd(b, dataAt, 2); n != 2 {
		t.Fatalf("write b = %d, want 2", n)
	}
	if n := m.readFd(a, dataAt, 2); n != 2 {
		t.Fatalf("read a = %d, want 2", n)
	}
	buf := make([]byte, 2)
	if err := m.Mem.ReadBytes(dataAt, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "cd" {
		t.Fatalf("read a got %q, want cd", buf)
	}
}

func TestSocketErrorsAndFstat(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const (
		addrAt = 0x3000
		statAt = 0x3100
	)
	// bind on a descriptor that is not open is EBADF; on a file
	// it is ENOTSOCK (88).
	writeSockaddrIn(t, m, addrAt, loopback, 0)
	if ret := m.bind(42, addrAt, 16); ret != ebadf {
		t.Errorf("bind on bad fd = %#x, want EBADF", ret)
	}
	path := t.TempDir() + "/f.txt"
	if err := m.Mem.WriteBytes(0x3400, append([]byte(path), 0)); err != nil {
		t.Fatal(err)
	}
	fd := m.openat(atFDCWD, 0x3400, oCreat|2, 0o644)
	if ret := m.bind(fd, addrAt, 16); ret != ^uint64(87) {
		t.Errorf("bind on file = %#x, want -ENOTSOCK", ret)
	}
	// A bad address family is EAFNOSUPPORT (97).
	s := m.socket(afInet, sockStream, 0)
	if err := m.Mem.WriteUint16(addrAt, 99); err != nil {
		t.Fatal(err)
	}
	if ret := m.bind(s, addrAt, 16); ret != ^uint64(96) {
		t.Errorf("bind with family 99 = %#x, want -EAFNOSUPPORT", ret)
	}
	// Connecting to a port with no listener is ECONNREFUSED (111).
	writeSockaddrIn(t, m, addrAt, loopback, 1)
	if ret := m.connect(s, addrAt, 16); ret != ^uint64(110) {
		t.Errorf("connect to closed port = %#x, want -ECONNREFUSED", ret)
	}
	// fstat reports S_IFSOCK.
	if ret := m.fstat(s, statAt); ret != 0 {
		t.Fatalf("fstat = %#x, want 0", ret)
	}
	mode, err := m.Mem.ReadUint32(statAt + 16)
	if err != nil {
		t.Fatal(err)
	}
	if mode&0o170000 != 0o140000 {
		t.Errorf("socket st_mode type = %#o, want S_IFSOCK", mode&0o170000)
	}
}

func TestSetsockoptGetsockoptRoundTrip(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const (
		valAt = 0x3000
		lenAt = 0x3100
	)
	s := m.socket(afInet, sockStream, 0)
	if err := m.Mem.WriteUint32(valAt, 1); err != nil {
		t.Fatal(err)
	}
	// SO_REUSEADDR = 2 at SOL_SOCKET = 1.
	if ret := m.setsockopt(s, 1, 2, valAt, 4); ret != 0 {
		t.Fatalf("setsockopt = %#x, want 0", ret)
	}
	if err := m.Mem.WriteUint32(valAt, 0); err != nil {
		t.Fatal(err)
	}
	if err := m.Mem.WriteUint32(lenAt, 4); err != nil {
		t.Fatal(err)
	}
	if ret := m.getsockopt(s, 1, 2, valAt, lenAt); ret != 0 {
		t.Fatalf("getsockopt = %#x, want 0", ret)
	}
	v, err := m.Mem.ReadUint32(valAt)
	if err != nil {
		t.Fatal(err)
	}
	if v == 0 {
		t.Error("getsockopt SO_REUSEADDR = 0 after setting it to 1")
	}
}

func TestPollSocketReadiness(t *testing.T) {
	m := New(0x10000, CodeAddr)
	const (
		addrAt   = 0x3000
		nameAt   = 0x3100
		lenAt    = 0x3180
		pollAddr = 0x3200
		dataAt   = 0x3300
	)
	srv := m.socket(afInet, sockStream, 0)
	writeSockaddrIn(t, m, addrAt, loopback, 0)
	m.bind(srv, addrAt, 16)
	m.listen(srv, 5)
	port := socknamePort(t, m, srv, nameAt, lenAt)

	// No pending connection: the listener is not readable.
	setPollfds(t, m, pollAddr, [2]int16{int16(srv), pollIn})
	if n := m.ppoll(pollAddr, 1, 0); n != 0 {
		t.Fatalf("ppoll idle listener = %d, want 0", n)
	}
	cli := m.socket(afInet, sockStream, 0)
	writeSockaddrIn(t, m, addrAt, loopback, port)
	if ret := m.connect(cli, addrAt, 16); ret != 0 {
		t.Fatalf("connect = %#x, want 0", ret)
	}
	setPollfds(t, m, pollAddr, [2]int16{int16(srv), pollIn})
	if n := m.ppoll(pollAddr, 1, 0); n != 1 {
		t.Fatalf("ppoll listener with backlog = %d, want 1", n)
	}
	if got := revents(t, m, pollAddr, 0); got != pollIn {
		t.Errorf("listener revents = %#x, want POLLIN", got)
	}
	// A connected socket with unread data is readable.
	if err := m.Mem.WriteUint32(lenAt, 16); err != nil {
		t.Fatal(err)
	}
	acc := m.accept4(srv, nameAt, lenAt, 0)
	if err := m.Mem.WriteBytes(dataAt, []byte("z")); err != nil {
		t.Fatal(err)
	}
	m.writeFd(cli, dataAt, 1)
	setPollfds(t, m, pollAddr, [2]int16{int16(acc), pollIn})
	if n := m.ppoll(pollAddr, 1, 0); n != 1 {
		t.Fatalf("ppoll socket with data = %d, want 1", n)
	}
}
