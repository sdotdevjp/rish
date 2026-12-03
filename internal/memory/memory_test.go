package memory

import "testing"

func TestRoundtripAllWidths(t *testing.T) {
	m := New(1024)
	if err := m.WriteUint8(0, 0xab); err != nil {
		t.Fatal(err)
	}
	if err := m.WriteUint16(8, 0xbeef); err != nil {
		t.Fatal(err)
	}
	if err := m.WriteUint32(16, 0xdeadbeef); err != nil {
		t.Fatal(err)
	}
	if err := m.WriteUint64(24, 0x0123456789abcdef); err != nil {
		t.Fatal(err)
	}
	if v, _ := m.ReadUint8(0); v != 0xab {
		t.Errorf("u8 = %#x, want 0xab", v)
	}
	if v, _ := m.ReadUint16(8); v != 0xbeef {
		t.Errorf("u16 = %#x, want 0xbeef", v)
	}
	if v, _ := m.ReadUint32(16); v != 0xdeadbeef {
		t.Errorf("u32 = %#x, want 0xdeadbeef", v)
	}
	if v, _ := m.ReadUint64(24); v != 0x0123456789abcdef {
		t.Errorf("u64 = %#x, want 0x0123456789abcdef", v)
	}
}

func TestOutOfBoundsIsAnErrorNotAPanic(t *testing.T) {
	m := New(16)
	if _, err := m.ReadUint64(12); err == nil {
		t.Error("read past end: expected error")
	}
	if _, err := m.ReadUint8(16); err == nil {
		t.Error("read at end: expected error")
	}
}
