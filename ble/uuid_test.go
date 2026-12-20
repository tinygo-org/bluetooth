package ble

import (
	"reflect"
	"strings"
	"testing"
)

func TestUUIDString(t *testing.T) {
	checkUUID(t, New16BitUUID(0x1234), "00001234-0000-1000-8000-00805f9b34fb")
}

func checkUUID(t *testing.T, uuid UUID, check string) {
	if uuid.String() != check {
		t.Errorf("expected UUID %s but got %s", check, uuid.String())
	}
}

func TestParseUUIDTooSmall(t *testing.T) {
	_, e := ParseUUID("00001234-0000-1000-8000-00805f9b34f")
	if e != errInvalidUUID {
		t.Errorf("expected errInvalidUUID but got %v", e)
	}
}

func TestParseUUIDTooLarge(t *testing.T) {
	_, e := ParseUUID("00001234-0000-1000-8000-00805F9B34FB0")
	if e != errInvalidUUID {
		t.Errorf("expected errInvalidUUID but got %v", e)
	}
}

func TestStringUUID(t *testing.T) {
	uuidString := "00001234-0000-1000-8000-00805f9b34fb"
	u, e := ParseUUID(uuidString)
	if e != nil {
		t.Errorf("expected nil but got %v", e)
	}
	if u.String() != uuidString {
		t.Errorf("expected %s but got %s", uuidString, u.String())
	}
}

func TestStringUUIDUpperCase(t *testing.T) {
	uuidString := strings.ToUpper("00001234-0000-1000-8000-00805f9b34fb")
	u, e := ParseUUID(uuidString)
	if e != nil {
		t.Errorf("expected nil but got %v", e)
	}
	if !strings.EqualFold(u.String(), uuidString) {
		t.Errorf("%s does not match %s ignoring case", uuidString, u.String())
	}
}

func TestStringUUIDLowerCase(t *testing.T) {
	uuidString := strings.ToLower("00001234-0000-1000-8000-00805f9b34fb")
	u, e := ParseUUID(uuidString)
	if e != nil {
		t.Errorf("expected nil but got %v", e)
	}
	if !strings.EqualFold(u.String(), uuidString) {
		t.Errorf("%s does not match %s ignoring case", uuidString, u.String())
	}
}

func TestParse16(t *testing.T) {
	uuidString := "00001234-0000-1000-8000-00805f9b34fb"
	u, e := ParseUUID("1234")
	if e != nil {
		t.Errorf("expected nil but got %v", e)
	}
	if !strings.EqualFold(u.String(), uuidString) {
		t.Errorf("%s does not match %s ignoring case", uuidString, u.String())
	}
}

func TestParse32(t *testing.T) {
	uuidString := "abcd1234-0000-1000-8000-00805f9b34fb"
	u, e := ParseUUID("abcd1234")
	if e != nil {
		t.Errorf("expected nil but got %v", e)
	}
	if !strings.EqualFold(u.String(), uuidString) {
		t.Errorf("%s does not match %s ignoring case", uuidString, u.String())
	}
}

func TestNewUUID(t *testing.T) {
	uuidString := "abcd1234-0000-1000-8000-00805f9b34fb"
	uI, e := ParseUUID("abcd1234")
	if e != nil {
		t.Errorf("expected nil but got %v", e)
	}

	b, _ := uI.MarshalBinary()
	u := &UUID{}
	u.UnmarshalBinary(b)
	if !strings.EqualFold(u.String(), uuidString) {
		t.Errorf("%s does not match %s ignoring case", uuidString, u.String())
	}
}

func TestUUIDBytesRoundTrip(t *testing.T) {
	uuid := NewUUID([16]byte{0x0, 0x1, 0x2, 0x3, 0x4, 0x5, 0x6, 0x7, 0x8, 0x9, 0xa, 0xb, 0xc, 0xd, 0xe, 0xf})
	rt := NewUUID(uuid.BytesBigEndian())
	if uuid != rt {
		t.Errorf("%s does not match %s", uuid, rt)
	}
}

func BenchmarkUUIDToString(b *testing.B) {
	uuid, e := ParseUUID("00001234-0000-1000-8000-00805f9b34fb")
	if e != nil {
		b.Errorf("expected nil but got %v", e)
	}
	for i := 0; i < b.N; i++ {
		_ = uuid.String()
	}
}

func BenchmarkParseUUID(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_, e := ParseUUID("00001234-0000-1000-8000-00805f9b34fb")
		if e != nil {
			b.Errorf("expected nil but got %v", e)
		}
	}
}

func TestUUIDUnmarshalText2(t *testing.T) {
	uExpected := &UUID{}
	_ = uExpected.UnmarshalText([]byte("00001234-0000-1000-8000-00805f9b34fb"))
	u := &UUID{}
	_ = u.UnmarshalText([]byte("00001234-0000-1000-8000-00805f9b34fb"))
	if uExpected.String() != u.String() {
		t.Errorf("%s does not match %s ignoring case", uExpected.String(), u.String())
	}
}

func TestInvalidStringUUIDs(t *testing.T) {
	tests := []struct {
		name    string
		uuidStr string
	}{
		{
			name:    "short",
			uuidStr: "00001234-0000-10",
		},
		{
			name:    "even shorter",
			uuidStr: "000012",
		},
		{
			name:    "almost gone",
			uuidStr: "00",
		},
		{
			name:    "empty",
			uuidStr: "",
		},
		{
			name:    "invalid char",
			uuidStr: "1234abcg",
		},
		{
			name:    "invalid char",
			uuidStr: "g234",
		},
	}

	u := &UUID{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := u.UnmarshalText([]byte(tt.uuidStr)); err == nil {
				t.Errorf("UUID.UnmarshalText() did not return an error with invalid uuid: %s", tt.uuidStr)
			}
		})
	}
}

func TestInvalidUUID16(t *testing.T) {
	u := &UUID{}
	for i := 0; i < 4; i++ {
		b := []byte("1234")
		b[i] = byte('g')
		if err := u.UnmarshalText(b); err != errInvalidUUID {
			t.Errorf("UUID.UnmarshalText() did not return an error with invalid hex char at pos: %d", i)
		}
	}
}

func TestInvalidUUID32(t *testing.T) {
	u := &UUID{}
	for i := 0; i < 8; i++ {
		b := []byte("12345678")
		b[i] = byte('g')
		if err := u.UnmarshalText(b); err != errInvalidUUID {
			t.Errorf("UUID.UnmarshalText() did not return an error with invalid hex char at pos: %d", i)
		}
	}
}

func TestInvalidUUID128(t *testing.T) {
	u := &UUID{}
	for i := 0; i < 36; i++ {
		b := []byte("ffffffff-ffff-ffff-ffff-ffffffffffff")
		b[8] = byte('-')
		b[13] = byte('-')
		b[18] = byte('-')
		b[23] = byte('-')
		b[i] = byte('g')
		if err := u.UnmarshalText(b); err != errInvalidUUID {
			t.Errorf("UUID.UnmarshalText() did not return an error with invalid hex char at pos: %d", i)
		}
	}
}

func TestUUID_MarshalText(t *testing.T) {
	tests := []struct {
		name    string
		u       UUID
		want    []byte
		wantErr bool
	}{
		{
			name:    "16bin",
			u:       New16BitUUID(0x1234),
			want:    []byte("00001234-0000-1000-8000-00805f9b34fb"),
			wantErr: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.u.MarshalText()
			if (err != nil) != tt.wantErr {
				t.Errorf("UUID.MarshalText() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("UUID.MarshalText() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestUUID_UnmarshalBinary(t *testing.T) {
	tests := []struct {
		name    string
		uuid    []byte
		wantErr bool
	}{
		{
			name:    "Empty",
			uuid:    []byte{},
			wantErr: true,
		},
		{
			name:    "Too small",
			uuid:    []byte{2, 3, 4},
			wantErr: true,
		},
		{
			name:    "Too long",
			uuid:    []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17},
			wantErr: true,
		},
	}

	u := &UUID{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := u.UnmarshalBinary(tt.uuid); (err != nil) != tt.wantErr {
				t.Errorf("UUID.UnmarshalBinary() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestUUID_Replace16BitComponent(t *testing.T) {
	type args struct {
		component uint16
	}
	tests := []struct {
		name      string
		uuid      UUID
		component uint16
		want      UUID
	}{
		{
			name:      "replace",
			uuid:      New16BitUUID(0x1234),
			component: 0x4567,
			want:      New16BitUUID(0x4567),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.uuid.Replace16BitComponent(tt.component); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("UUID.Replace16BitComponent() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestUUIDShortForms(t *testing.T) {
	tests := []struct {
		name   string
		uuid   UUID
		is16   bool
		is32   bool
		get16  uint16
		get32  uint32
		string string
	}{
		{
			name:   "16-bit",
			uuid:   New16BitUUID(0x180D),
			is16:   true,
			is32:   true,
			get16:  0x180D,
			get32:  0x180D,
			string: "0000180d-0000-1000-8000-00805f9b34fb",
		},
		{
			name:   "32-bit",
			uuid:   New32BitUUID(0x12345678),
			is16:   false,
			is32:   true,
			get16:  0x5678,
			get32:  0x12345678,
			string: "12345678-0000-1000-8000-00805f9b34fb",
		},
		{
			name:   "32-bit with small value",
			uuid:   New32BitUUID(0xFFFF),
			is16:   true,
			is32:   true,
			get16:  0xFFFF,
			get32:  0xFFFF,
			string: "0000ffff-0000-1000-8000-00805f9b34fb",
		},
		{
			name:   "128-bit",
			uuid:   NewUUID([16]byte{0x6e, 0x40, 0x00, 0x01, 0xb5, 0xa3, 0xf3, 0x93, 0xe0, 0xa9, 0xe5, 0x0e, 0x24, 0xdc, 0xca, 0x9e}),
			is16:   false,
			is32:   false,
			get16:  0x0001,
			get32:  0x6e400001,
			string: "6e400001-b5a3-f393-e0a9-e50e24dcca9e",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.uuid.Is16Bit(); got != tt.is16 {
				t.Errorf("Is16Bit() = %v, want %v", got, tt.is16)
			}
			if got := tt.uuid.Is32Bit(); got != tt.is32 {
				t.Errorf("Is32Bit() = %v, want %v", got, tt.is32)
			}
			if got := tt.uuid.Get16Bit(); got != tt.get16 {
				t.Errorf("Get16Bit() = %#x, want %#x", got, tt.get16)
			}
			if got := tt.uuid.Get32Bit(); got != tt.get32 {
				t.Errorf("Get32Bit() = %#x, want %#x", got, tt.get32)
			}
			checkUUID(t, tt.uuid, tt.string)
		})
	}
}

func TestUUIDFromBytes(t *testing.T) {
	tests := []UUID{
		New16BitUUID(0x2A37),
		New32BitUUID(0xDEADBEEF),
		NewUUID([16]byte{0x6e, 0x40, 0x00, 0x01, 0xb5, 0xa3, 0xf3, 0x93, 0xe0, 0xa9, 0xe5, 0x0e, 0x24, 0xdc, 0xca, 0x9e}),
		{},
	}
	for _, want := range tests {
		if got := UUIDFromBytes(want.BytesLittleEndian()); got != want {
			t.Errorf("UUIDFromBytes(%v.BytesLittleEndian()) = %v", want, got)
		}
	}

	b := [16]byte{0xfb, 0x34, 0x9b, 0x5f, 0x80, 0x00, 0x00, 0x80, 0x00, 0x10, 0x00, 0x00, 0x0d, 0x18, 0x00, 0x00}
	if got := UUIDFromBytes(b); got != New16BitUUID(0x180D) {
		t.Errorf("UUIDFromBytes(%x) = %v, want %v", b, got, New16BitUUID(0x180D))
	}
}
