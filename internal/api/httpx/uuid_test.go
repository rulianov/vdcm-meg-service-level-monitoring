package httpx

import "testing"

func TestIsUUID(t *testing.T) {
	for s, want := range map[string]bool{
		"0192f5a0-7c1e-7d2a-8b3c-4d5e6f708192":  true,
		"0192F5A0-7C1E-7D2A-8B3C-4D5E6F708192":  true,
		"":                                      false,
		"not-a-uuid":                            false,
		"0192f5a0-7c1e-7d2a-8b3c-4d5e6f70819":   false,
		"0192f5a07c1e7d2a8b3c4d5e6f708192":      false,
		"0192f5a0-7c1e-7d2a-8b3c-4d5e6f70819g":  false,
		"0192f5a0-7c1e-7d2a-8b3c-4d5e6f7081921": false,
		"{0192f5a0-7c1e-7d2a-8b3c-4d5e6f70819}": false,
	} {
		if got := IsUUID(s); got != want {
			t.Errorf("IsUUID(%q) = %v, want %v", s, got, want)
		}
	}
	if got := UUIDs([]string{"x", "0192f5a0-7c1e-7d2a-8b3c-4d5e6f708192", ""}); len(got) != 1 {
		t.Errorf("UUIDs: %v", got)
	}
}
