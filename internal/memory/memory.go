// Package memory implements guest physical memory: one flat,
// byte-addressable RAM region.
//
// Guest addresses are offsets into this region for now. A page-table
// based address space (Sv39) is a later milestone; the load/store API
// is shaped so that translation can be inserted behind it.
package memory

import (
	"encoding/binary"
	"fmt"
)

// Memory is a flat guest RAM region.
type Memory struct {
	data []byte
}

func New(size int) *Memory {
	return &Memory{data: make([]byte, size)}
}

func (m *Memory) Size() uint64 {
	return uint64(len(m.data))
}

// Snapshot returns a copy of the whole memory contents. Together with
// Restore it is how the machine implements fork: the parent's memory
// is snapshotted before the child runs and restored when it exits.
func (m *Memory) Snapshot() []byte {
	out := make([]byte, len(m.data))
	copy(out, m.data)
	return out
}

// Restore replaces the memory contents with a snapshot taken earlier
// (which must have the same size).
func (m *Memory) Restore(snap []byte) {
	copy(m.data, snap)
}

func (m *Memory) slice(addr uint64, length int) ([]byte, error) {
	if length < 0 || addr > uint64(len(m.data)) || uint64(length) > uint64(len(m.data))-addr {
		return nil, fmt.Errorf("guest memory access out of bounds: addr=%#x len=%d size=%#x", addr, length, len(m.data))
	}
	return m.data[addr : addr+uint64(length)], nil
}

func (m *Memory) ReadBytes(addr uint64, buf []byte) error {
	s, err := m.slice(addr, len(buf))
	if err != nil {
		return err
	}
	copy(buf, s)
	return nil
}

func (m *Memory) WriteBytes(addr uint64, bytes []byte) error {
	s, err := m.slice(addr, len(bytes))
	if err != nil {
		return err
	}
	copy(s, bytes)
	return nil
}

func (m *Memory) ReadUint8(addr uint64) (uint8, error) {
	s, err := m.slice(addr, 1)
	if err != nil {
		return 0, err
	}
	return s[0], nil
}

func (m *Memory) ReadUint16(addr uint64) (uint16, error) {
	s, err := m.slice(addr, 2)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint16(s), nil
}

func (m *Memory) ReadUint32(addr uint64) (uint32, error) {
	s, err := m.slice(addr, 4)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(s), nil
}

func (m *Memory) ReadUint64(addr uint64) (uint64, error) {
	s, err := m.slice(addr, 8)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(s), nil
}

func (m *Memory) WriteUint8(addr uint64, v uint8) error {
	return m.WriteBytes(addr, []byte{v})
}

func (m *Memory) WriteUint16(addr uint64, v uint16) error {
	var b [2]byte
	binary.LittleEndian.PutUint16(b[:], v)
	return m.WriteBytes(addr, b[:])
}

func (m *Memory) WriteUint32(addr uint64, v uint32) error {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	return m.WriteBytes(addr, b[:])
}

func (m *Memory) WriteUint64(addr uint64, v uint64) error {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	return m.WriteBytes(addr, b[:])
}
