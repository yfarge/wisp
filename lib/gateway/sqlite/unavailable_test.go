package sqlite

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

// Unavailable tells an error that fails every write, the store's, from
// one about what a write said.
func TestUnavailableTellsTheStoresErrorsFromAWrites(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, written := st.DB.Exec(`INSERT INTO task (id) VALUES ('nope')`) // breaks a constraint
	if written == nil || Unavailable(written) {
		t.Errorf("a write's own error %v counts as the store's", written)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	_, closed := st.DB.Exec(`SELECT 1`)
	for _, err := range []error{closed, fmt.Errorf("apply: %w", closed), context.Canceled, context.DeadlineExceeded} {
		if !Unavailable(err) {
			t.Errorf("Unavailable(%v) = false", err)
		}
	}
	if Unavailable(nil) || Unavailable(errors.New("pane gone")) {
		t.Error("an error that isn't the store's counts as one")
	}
}
