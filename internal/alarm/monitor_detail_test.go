package alarm

import "testing"

func TestSameDetail(t *testing.T) {
	stored := `{"warnings": ["a", "b"], "n": 2}`
	for _, c := range []struct {
		name string
		want map[string]any
		same bool
	}{
		{"equal", map[string]any{"n": 2, "warnings": []string{"a", "b"}}, true},
		{"fewer warnings", map[string]any{"n": 2, "warnings": []string{"a"}}, false},
		{"other order", map[string]any{"n": 2, "warnings": []string{"b", "a"}}, false},
		{"extra key", map[string]any{"n": 2, "warnings": []string{"a", "b"}, "x": 1}, false},
		{"nil", nil, false},
	} {
		if got := sameDetail(stored, c.want); got != c.same {
			t.Errorf("%s: %v, want %v", c.name, got, c.same)
		}
	}
	if !sameDetail(`{}`, nil) || sameDetail(`not json`, nil) {
		t.Error("an empty detail equals nil; unreadable stored text never equals")
	}
}
