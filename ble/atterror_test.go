package ble

import "testing"

func TestAttributeProtocolError(t *testing.T) {
	tests := []struct {
		err      AttributeProtocolError
		name     string
		desc     string
		errorStr string
	}{
		{
			err:      ErrAttInvalidHandle,
			name:     "Invalid Handle",
			desc:     "The attribute handle given was not valid on this server.",
			errorStr: "ATT error 0x01 (Invalid Handle): The attribute handle given was not valid on this server.",
		},
		{
			err:      ErrAttNotFound,
			name:     "Attribute Not Found",
			desc:     "No attribute found within the given attribute handle range.",
			errorStr: "ATT error 0x0a (Attribute Not Found): No attribute found within the given attribute handle range.",
		},
		{
			err:      0x80,
			name:     "Application Error",
			desc:     "Application error code defined by a higher layer specification (0x80).",
			errorStr: "ATT error 0x80 (Application Error): Application error code defined by a higher layer specification (0x80).",
		},
		{
			err:      0x9F,
			name:     "Application Error",
			desc:     "Application error code defined by a higher layer specification (0x9f).",
			errorStr: "ATT error 0x9f (Application Error): Application error code defined by a higher layer specification (0x9f).",
		},
		{
			err:      0xE0,
			name:     "Common Profile and Service Error",
			desc:     "Common profile and service error code (0xe0).",
			errorStr: "ATT error 0xe0 (Common Profile and Service Error): Common profile and service error code (0xe0).",
		},
		{
			err:      0xFF,
			name:     "Common Profile and Service Error",
			desc:     "Common profile and service error code (0xff).",
			errorStr: "ATT error 0xff (Common Profile and Service Error): Common profile and service error code (0xff).",
		},
		{
			err:      0x00,
			name:     "Reserved",
			desc:     "Reserved for future use (0x00).",
			errorStr: "ATT error 0x00 (Reserved): Reserved for future use (0x00).",
		},
		{
			err:      0xA0,
			name:     "Reserved",
			desc:     "Reserved for future use (0xa0).",
			errorStr: "ATT error 0xa0 (Reserved): Reserved for future use (0xa0).",
		},
	}
	for _, tt := range tests {
		if got := tt.err.Code(); got != uint8(tt.err) {
			t.Errorf("AttributeProtocolError(%#x).Code() = %#x", uint8(tt.err), got)
		}
		if got := tt.err.Name(); got != tt.name {
			t.Errorf("AttributeProtocolError(%#x).Name() = %q, want %q", tt.err.Code(), got, tt.name)
		}
		if got := tt.err.Description(); got != tt.desc {
			t.Errorf("AttributeProtocolError(%#x).Description() = %q, want %q", tt.err.Code(), got, tt.desc)
		}
		if got := tt.err.Error(); got != tt.errorStr {
			t.Errorf("AttributeProtocolError(%#x).Error() = %q, want %q", tt.err.Code(), got, tt.errorStr)
		}
	}
}

func TestAttributeProtocolErrorAllKnownHaveNames(t *testing.T) {
	for code, d := range attErrors {
		if d.name == "" || d.description == "" {
			t.Errorf("ATT error %#x has empty name or description", uint8(code))
		}
		if code.Name() != d.name {
			t.Errorf("ATT error %#x Name() = %q, want %q", uint8(code), code.Name(), d.name)
		}
	}
}
