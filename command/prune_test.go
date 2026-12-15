package command

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

func TestOlderThanTakesDaysOrWeeks(t *testing.T) {
	for in, want := range map[string]time.Duration{"45": 45 * 24 * time.Hour, "45d": 45 * 24 * time.Hour, "8w": 56 * 24 * time.Hour} {
		if got, err := parseAge(in); err != nil || got != want {
			t.Errorf("parseAge(%q) = %v, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "x", "-3", "3h"} {
		if _, err := parseAge(bad); err == nil {
			t.Errorf("parseAge(%q) accepted", bad)
		}
	}
}

func TestAboutSize(t *testing.T) {
	for kb, want := range map[int64]string{0: "-", 512: "about 512 KB", 2048: "about 2 MB", 3 * 1024 * 1024: "about 3.0 GB"} {
		if got := aboutSize(kb); got != want {
			t.Errorf("aboutSize(%d) = %q, want %q", kb, got, want)
		}
	}
}

// candidate is a prune candidate of worktree a/backend's shape.
func candidate(name, state string, archived bool) pruneCandidate {
	return pruneCandidate{PruneCandidate: wire.PruneCandidate{Worktree: name + "/backend", Task: name, State: state, Archived: archived}}
}

func TestPruneAsksAboutEachAndNeverForces(t *testing.T) {
	dirty := candidate("b", "dormant", false)
	dirty.dirty = 2
	cands := []pruneCandidate{candidate("a", "dormant", false), dirty, candidate("c", "archived", true)}
	var did []string
	act := func(verb string, c pruneCandidate) error { did = append(did, verb+" "+c.Worktree); return nil }
	var out bytes.Buffer
	if err := askEach(strings.NewReader("r\nr\na\ns\n"), &out, cands, act); err != nil {
		t.Errorf("askEach = %v", err)
	}
	// b has uncommitted changes: r is refused and asked again, then archived.
	if strings.Join(did, ", ") != "remove a/backend, archive b/backend" {
		t.Errorf("did %q\n%s", did, out.String())
	}
	if !strings.Contains(out.String(), "won't remove b/backend") {
		t.Errorf("no refusal shown:\n%s", out.String())
	}
}

func TestPruneWontRemoveWhatGitCouldntCheck(t *testing.T) {
	c := candidate("a", "dormant", false)
	c.checkErr = errors.New("index file corrupt")
	var did []string
	act := func(verb string, c pruneCandidate) error { did = append(did, verb+" "+c.Worktree); return nil }
	var out bytes.Buffer
	if err := askEach(strings.NewReader("r\ns\n"), &out, []pruneCandidate{c}, act); err != nil {
		t.Errorf("askEach = %v", err)
	}
	if len(did) != 0 {
		t.Errorf("did %q\n%s", did, out.String())
	}
	if !strings.Contains(out.String(), "couldn't check") {
		t.Errorf("no reason shown:\n%s", out.String())
	}
}

// An answer that ends prune stops the asking there: the candidates after
// it aren't asked about.
func TestAnAnswerThatEndsPruneAsksNoMore(t *testing.T) {
	cands := []pruneCandidate{candidate("a", "dormant", false), candidate("b", "dormant", false)}
	var did []string
	act := func(verb string, c pruneCandidate) error {
		did = append(did, verb+" "+c.Worktree)
		return errPruneStopped
	}
	var out bytes.Buffer
	err := askEach(strings.NewReader("a\na\n"), &out, cands, act)
	if !errors.Is(err, errPruneStopped) || strings.Join(did, ", ") != "archive a/backend" || strings.Contains(out.String(), "b/backend") {
		t.Errorf("askEach = %v, did %q; want it stopped after a's archive, and b not asked about\n%s", err, did, out.String())
	}
}

// pruneSandbox has two tasks of backend with no session, which wisp
// prune finds: a-old, untouched for 60 days, and b-gone, whose worktree
// was deleted by hand.
func pruneSandbox(t *testing.T) *sandbox {
	t.Helper()
	s := newSandbox(t, "")
	src := s.Repo("backend")
	// The one commit, which each task's branch starts on, made 60 days ago.
	at := time.Now().AddDate(0, 0, -60).Format(time.RFC3339)
	s.Run(src, "sh", "-c", "GIT_COMMITTER_DATE="+at+" git commit -q --amend --no-edit --allow-empty --date="+at)
	s.Run(src, "git", "push", "-q", "-f", "origin", "main")
	for _, name := range []string{"a-old", "b-gone"} {
		if out, err := s.Wisp(src, "add", name, "--no-attach"); err != nil {
			t.Fatalf("wisp add %s: %v\n%s", name, err, out)
		}
		s.Tmux("kill-session", "-t", "="+name+":")
	}
	if err := os.RemoveAll(s.Path("worktrees/b-gone/backend")); err != nil {
		t.Fatal(err)
	}
	return s
}

// An answer whose run fails says today's line on stdout, after its
// question: wisp: wisp <verb> <ref>: and the last line wisp <verb> <ref>
// would have said. The next one is asked.
func TestAPruneAnswerThatFailsSaysItsLastLine(t *testing.T) {
	s := pruneSandbox(t)
	fail := []string{"WISP_FAIL_ACTIVITY=archive/archive=conflict"}

	stdout, stderr, code := s.WispSplit("wisp prune --yes", s.Home, fail, "a\ns\n", "prune", "--yes")
	s.archivedWhole("a-old", false)

	// What wisp archive itself says of the same failure.
	_, alone, _ := s.WispSplit("wisp archive", s.Home, fail, "", "archive", "a-old")
	last := strings.TrimPrefix(lastLine(alone), "wisp: ")
	want := "\n\na-old/backend (dormant, -): [a]rchive, [r]emove, [s]kip? wisp: wisp archive a-old: " + last + "\n" +
		"b-gone/backend (worktree gone, -): [r]emove, [s]kip? "
	if code != 0 || stderr != "" || !strings.Contains(last, "failpoint") || !strings.HasSuffix(stdout, want) {
		t.Errorf("exit %d, stderr %q; want 0, nothing, and stdout ending %q:\n%s", code, stderr, want, stdout)
	}
}

// archivedWhole checks that every worktree of the task called name is
// archived (want) or none is.
func (s *sandbox) archivedWhole(name string, want bool) {
	s.T.Helper()
	got := s.archivedByRepo(name)
	if len(got) == 0 {
		s.T.Fatalf("%s has no worktrees", name)
	}
	for repo, archived := range got {
		if archived != want {
			s.T.Errorf("%s/%s archived %v, want %v", name, repo, archived, want)
		}
	}
}

// archivedByRepo reads each worktree record of a task: repo → archived.
func (s *sandbox) archivedByRepo(taskName string) map[string]bool {
	s.T.Helper()
	st, err := sqlite.Open(s.Path("state/wisp/wisp.db"))
	if err != nil {
		s.T.Fatal(err)
	}
	defer st.Close()
	rows, err := st.DB.Query(`SELECT w.repo_name, w.archived FROM worktree w
		JOIN task_member m ON m.worktree_id = w.id
		WHERE m.task_id = (SELECT id FROM task WHERE name = ?)`, taskName)
	if err != nil {
		s.T.Fatal(err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var repo string
		var archived bool
		if err := rows.Scan(&repo, &archived); err != nil {
			s.T.Fatal(err)
		}
		out[repo] = archived
	}
	return out
}
