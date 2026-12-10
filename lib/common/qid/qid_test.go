package qid

import "testing"

func TestNewDisplayIDIsShortAndUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		id := NewDisplayID()
		if len(id) != 8 {
			t.Fatalf("NewDisplayID() = %q, want 8 characters", id)
		}
		if seen[id] {
			t.Fatalf("NewDisplayID() repeated %q", id)
		}
		seen[id] = true
	}
}
