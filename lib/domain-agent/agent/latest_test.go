package agent

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent/internal/db"
	"wisp/lib/gateway/sqlite"
)

// latestAgent is the subquery that finds a pane's latest agent, as every
// copy writes it once its alias is l and its pane is ?.
const latestAgent = `SELECT l.id FROM agent l WHERE l.pane_id = ? ` +
	`ORDER BY l.ended_at IS NULL DESC, l.ended_at DESC, l.started_at DESC, l.rowid DESC LIMIT 1`

var (
	sqlComment = regexp.MustCompile(`--[^\n]*`)
	space      = regexp.MustCompile(`\s+`)
	limitOne   = regexp.MustCompile(` LIMIT 1\b`) // not LIMIT 10
	copyHead   = regexp.MustCompile(`SELECT (\w+)\.id FROM agent (\w+) WHERE (\w+)\.pane_id = (\S+) ORDER BY `)
)

// latestAgentCopies reads a queries.sql and gives each copy of the
// latest-agent subquery in it, with its alias written l and its pane ?.
func latestAgentCopies(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := space.ReplaceAllString(sqlComment.ReplaceAllString(string(b), ""), " ")
	var out []string
	for _, m := range copyHead.FindAllStringSubmatchIndex(text, -1) {
		alias := text[m[2]:m[3]]
		if text[m[4]:m[5]] != alias || text[m[6]:m[7]] != alias {
			t.Errorf("%s: a copy names its alias %q inconsistently: %s", path, alias, text[m[0]:m[1]])
		}
		end := limitOne.FindStringIndex(text[m[0]:])
		if end == nil {
			t.Fatalf("%s: a copy has no LIMIT 1: %s", path, text[m[0]:])
		}
		c := text[m[0] : m[0]+end[1]]
		c = strings.Replace(c, "pane_id = "+text[m[8]:m[9]], "pane_id = ?", 1)
		c = strings.ReplaceAll(c, "agent "+alias+" ", "agent l ")
		c = regexp.MustCompile(`\b`+regexp.QuoteMeta(alias)+`\.`).ReplaceAllString(c, "l.")
		out = append(out, c)
	}
	if n := strings.Count(text, "ended_at IS NULL DESC"); n != len(out) {
		t.Errorf("%s: %d orderings by ended_at IS NULL DESC, but %d copies found: one is written another way", path, n, len(out))
	}
	return out
}

// The latest-agent subquery is written out in each of agent's queries that
// needs it, and domain-status's queries.sql copies it until stage 7: hooks
// read one pane at a time, and the status line isn't an Item. Every copy
// is the same, apart from its alias and the pane it is given, so every
// query picks the same agent; TestLatestAgentOfAPane checks what that
// agent is.
func TestEveryLatestAgentSubqueryIsTheSame(t *testing.T) {
	for path, want := range map[string]int{
		"queries.sql":                            10,
		"../../domain-status/status/queries.sql": 4,
	} {
		copies := latestAgentCopies(t, path)
		if len(copies) != want {
			t.Errorf("%s: %d copies of the latest-agent subquery, want %d", path, len(copies), want)
		}
		for i, c := range copies {
			if c != latestAgent {
				t.Errorf("%s: copy %d is\n  %s\nwant\n  %s", path, i+1, c, latestAgent)
			}
		}
	}
}

// A pane's latest agent is its open agent; with none open, the one that
// ended last; between those that ended together, the one that started
// last; and between those that also started together, the one recorded
// last. domain-status's TestStatusPicksAgentsLatestAgent gives its copies
// the same agents.
func TestLatestAgentOfAPane(t *testing.T) {
	f := newFixture(t)
	for _, l := range []string{"p1", "p2", "p3", "p"} {
		f.register(t, paneOf(t, l), "", "")
	}
	insert := func(n uint64, label, started, ended string) ID {
		t.Helper()
		id := qidtest.ID[qid.Agent](n)
		if _, err := f.st.DB.Exec(`INSERT INTO agent (id, display_id, task_id, pane_id, harness, started_at, ended_at)
			VALUES (?, ?, ?, ?, 'claude', ?, NULLIF(?, ''))`, string(id), id.DisplayID(), string(f.taskID),
			string(paneOf(t, label)), started, ended); err != nil {
			t.Fatal(err)
		}
		return id
	}
	const t1, t2, t3, t4, t5 = "2026-12-10T01:00:00Z", "2026-12-10T02:00:00Z", "2026-12-10T03:00:00Z", "2026-12-10T04:00:00Z", "2026-12-10T05:00:00Z"
	// p1: the open agent, though another started after it.
	insert(1, "p1", t2, t3)
	open := insert(2, "p1", t1, "")
	// p2: none open; the one that ended last, though it started first.
	endedLast := insert(3, "p2", t1, t4)
	insert(4, "p2", t2, t3)
	// p3: ended together; the one that started last.
	startedLast := insert(5, "p3", t2, t5)
	insert(6, "p3", t1, t5)
	// p: ended and started together; the one recorded last.
	insert(7, "p", t1, t5)
	recordedLast := insert(8, "p", t1, t5)

	q := db.New(f.st.DB)
	for label, want := range map[string]ID{"p1": open, "p2": endedLast, "p3": startedLast, "p": recordedLast} {
		got, err := q.LatestAgentOfPane(background, sqlite.Value(string(paneOf(t, label))))
		if err != nil || ID(got) != want {
			t.Errorf("latest agent of %s = %s, %v; want %s", label, got, err, want)
		}
	}
}
