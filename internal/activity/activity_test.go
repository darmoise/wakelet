package activity

import "testing"

func TestParseKey(t *testing.T) {
	tests := []struct {
		in     string
		vk     uint16
		code   uint16
		keysym string
	}{
		{"f15", 0x7E, 185, "F15"},
		{"F15", 0x7E, 185, "F15"},
		{"f13", 0x7C, 183, "F13"},
		{"f14", 0x7D, 184, "F14"},
		{"f16", 0x7F, 186, "F16"},
		{"f24", 0x87, 194, "F24"},
		{"scrolllock", 0x91, 70, "Scroll_Lock"},
		{"ScrollLock", 0x91, 70, "Scroll_Lock"},
		{"shift", 0x10, 42, "Shift_L"},
	}
	for _, tt := range tests {
		k, err := ParseKey(tt.in)
		if err != nil {
			t.Errorf("%s: %v", tt.in, err)
			continue
		}
		if k.VK != tt.vk || k.Code != tt.code || k.Keysym != tt.keysym {
			t.Errorf("%s: got %+v", tt.in, k)
		}
	}
	for _, bad := range []string{"bogus", "", "f12", "f25"} {
		if _, err := ParseKey(bad); err == nil {
			t.Errorf("%q: expected error", bad)
		}
	}
}

func TestParseMode(t *testing.T) {
	for _, m := range []string{"mouse", "key", "both", "inhibit"} {
		if _, err := ParseMode(m); err != nil {
			t.Error(err)
		}
	}
	if _, err := ParseMode("foo"); err == nil {
		t.Error("expected error")
	}
}
