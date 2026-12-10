package sqlite

import (
	"strings"
	"testing"
)

// Migration 16 stores what these functions return: never change them.
func TestLegacyFunctionsAreFixed(t *testing.T) {
	st, err := Open(testPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	const want = "qid::task:01a25518-857b-77ed-8d33-7757ed0d3377"
	var got, display string
	if err := st.DB.QueryRow("SELECT wisp_legacy_qid('task', 'k7wq2m3x', '2026-12-08T10:00:00.123456789Z')").Scan(&got); err != nil || got != want {
		t.Errorf("wisp_legacy_qid = %q, %v; want %q", got, err, want)
	}
	if err := st.DB.QueryRow("SELECT wisp_display_id(?)", want).Scan(&display); err != nil || display != "k7wq2m3x" {
		t.Errorf("wisp_display_id = %q, %v; want k7wq2m3x", display, err)
	}

	err = st.DB.QueryRow("SELECT wisp_legacy_qid('task', 't1', '2026-12-08T10:00:00.123456789Z')").Scan(&got)
	if err == nil || !strings.Contains(err.Error(), `"t1"`) {
		t.Errorf("wisp_legacy_qid of t1 = %q, %v; want an error naming \"t1\"", got, err)
	}
	for _, q := range []string{
		"SELECT wisp_legacy_qid('task', 'k7wq2m3x', 'now')",
		"SELECT wisp_legacy_qid('task', 'k7wq2m3x', NULL)",
		"SELECT wisp_display_id('k7wq2m3x')",
	} {
		if err := st.DB.QueryRow(q).Scan(&got); err == nil {
			t.Errorf("%s = %q, want an error", q, got)
		}
	}
}
