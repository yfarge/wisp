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

// Migration 23 stores what wisp_seq_qid returns as each old setup run's
// id: never change it. It is qid.FromEntitySeq, pinned by its golden test.
func TestSeqQidIsFixed(t *testing.T) {
	st, err := Open(testPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var got string
	const want = "qid::setup_run:01a25518-857b-7000-8000-000000000011"
	if err := st.DB.QueryRow("SELECT wisp_seq_qid('setup_run', 17, '2026-12-08T10:00:00.123456789Z')").Scan(&got); err != nil || got != want {
		t.Errorf("wisp_seq_qid = %q, %v; want %q", got, err, want)
	}
	// A time that isn't one dates it at the Unix epoch, as wisp_event_qid does.
	if err := st.DB.QueryRow("SELECT wisp_seq_qid('setup_run', 1, 'now')").Scan(&got); err != nil ||
		got != "qid::setup_run:00000000-0000-7000-8000-000000000001" {
		t.Errorf("wisp_seq_qid at 'now' = %q, %v; want the epoch's", got, err)
	}
	for _, q := range []string{
		"SELECT wisp_seq_qid('setup-run', 1, '2026-12-08T10:00:00Z')",
		"SELECT wisp_seq_qid('setup_run', '1', '2026-12-08T10:00:00Z')",
		"SELECT wisp_seq_qid(NULL, 1, '2026-12-08T10:00:00Z')",
	} {
		if err := st.DB.QueryRow(q).Scan(&got); err == nil {
			t.Errorf("%s = %q, want an error", q, got)
		}
	}
}
