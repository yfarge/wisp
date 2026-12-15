package command

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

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

// prompts are the questions wisp prune --yes asks about pruneSandbox's
// two tasks.
const prompts = "a-old/backend (dormant, -): [a]rchive, [r]emove, [s]kip? " +
	"b-gone/backend (worktree gone, -): [r]emove, [s]kip? "

// wisp prune lists what wispd plans (GET /v1/prune), with what removing
// each would lose, and never opens the store itself (WISP_FORBID_STORE,
// as testkit.ForbidStoreFor runs every wisp prune).
func TestPruneListsWhatWispdPlans(t *testing.T) {
	s := pruneSandbox(t)

	stdout, stderr, code := s.WispSplit("wisp prune", s.Home, nil, "", "prune")
	if code != 0 || stderr != "" {
		t.Fatalf("exit %d, stderr %q; want 0 and nothing\n%s", code, stderr, stdout)
	}
	lines := strings.Split(stdout, "\n")
	if len(lines) != 7 || !strings.HasPrefix(lines[0], "WORKTREE") ||
		!strings.HasPrefix(strings.Join(strings.Fields(lines[1]), " "), "a-old/backend dormant 60d - ") ||
		strings.Join(strings.Fields(lines[2]), " ") != "b-gone/backend worktree gone - - -" ||
		lines[3] != "Disk is what du counts; pnpm's shared files make it more than removing frees." ||
		lines[5] != "A dry run: wisp prune --yes asks about each, to archive, remove or skip it." {
		t.Errorf("stdout:\n%s", stdout)
	}

	// A worktree that's gone is listed at any age.
	stdout, stderr, code = s.WispSplit("wisp prune --older-than 61", s.Home, nil, "", "prune", "--older-than", "61")
	if code != 0 || stderr != "" || strings.Contains(stdout, "a-old") || !strings.Contains(stdout, "b-gone/backend") {
		t.Errorf("exit %d, stderr %q; want 0, nothing, and only b-gone listed:\n%s", code, stderr, stdout)
	}
}

// With nothing to put away, wisp prune says so.
func TestPruneWithNothingUntouchedSaysSo(t *testing.T) {
	s := newSandbox(t, "")

	stdout, stderr, code := s.WispSplit("wisp prune --older-than 8w", s.Home, nil, "", "prune", "--older-than", "8w")
	if code != 0 || stdout != "wisp: nothing untouched for 56d\n" || stderr != "" {
		t.Errorf("exit %d, stdout %q, stderr %q; want 0 and nothing untouched", code, stdout, stderr)
	}
}

// Each answer is wispd's archive or remove run (POST /v1/tasks/archive
// and /v1/tasks/remove), said as before: nothing, when it succeeds.
func TestPruneArchivesAndRemovesThroughWispd(t *testing.T) {
	s := pruneSandbox(t)

	stdout, stderr, code := s.WispSplit("wisp prune --yes", s.Home, nil, "a\nr\n", "prune", "--yes")
	if code != 0 || stderr != "" || !strings.HasSuffix(stdout, "\n\n"+prompts) {
		t.Errorf("exit %d, stderr %q; want 0, nothing, and stdout ending with the two questions:\n%s", code, stderr, stdout)
	}
	s.archivedWhole("a-old", true)
	if got := s.query("SELECT count(*) FROM worktree WHERE name = 'b-gone'"); got != "0" {
		t.Errorf("b-gone has %s worktrees left, want none", got)
	}
	if got := s.query("SELECT group_concat(workflow || ' ' || state, ', ') FROM (SELECT * FROM workflow_run ORDER BY started_at)"); !strings.Contains(got, "archive completed") || !strings.Contains(got, "remove completed") {
		t.Errorf("the runs are %q, want a completed archive and remove", got)
	}
}

// wisp prune posts each answer to wispd itself: it starts no wisp archive
// or wisp remove. Every process of the test build records its arguments
// in WISP_TEST_ARGV_LOG's file.
func TestPruneRunsNoChildWisp(t *testing.T) {
	s := pruneSandbox(t)
	argv := s.Path("argv.log")

	stdout, stderr, code := s.WispSplit("wisp prune --yes", s.Home, []string{"WISP_TEST_ARGV_LOG=" + argv}, "a\nr\n", "prune", "--yes")
	if code != 0 {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	b, err := os.ReadFile(argv)
	if err != nil {
		t.Fatal(err)
	}
	ran := strings.Split(strings.TrimSpace(string(b)), "\n")
	if ran[0] != "prune --yes" {
		t.Fatalf("the first wisp recorded is %q, want prune --yes: %q", ran[0], ran)
	}
	for _, args := range ran[1:] {
		if verb, _, _ := strings.Cut(args, " "); verb == "archive" || verb == "remove" {
			t.Errorf("wisp prune started wisp %s", args)
		}
	}
	s.archivedWhole("a-old", true)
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

// A signal during an answer goes to its run, as wisp archive's would
// (Decision 29): a Ctrl-C cancels it. prune ends once the run does,
// quietly, exit 1, asking about nothing more.
func TestASignalDuringAnAnswerEndsPruneAfterThatRun(t *testing.T) {
	s := pruneSandbox(t)

	w := s.startWithInput([]string{pauseArchive("snapshot")}, "a\nr\n", "prune", "--yes")
	pause := s.waitForPause()
	w.signal(os.Interrupt)
	s.WaitFor("the archive to be cancelled", func() bool {
		return s.query("SELECT cancel FROM workflow_run WHERE workflow = 'archive'") == "1"
	})
	os.Remove(pause)
	out, code := w.wait()
	if code != 1 || !strings.HasSuffix(out, "\n\na-old/backend (dormant, -): [a]rchive, [r]emove, [s]kip? ") {
		t.Errorf("exit %d, want 1, saying nothing after the first question:\n%s", code, out)
	}
	s.archivedWhole("a-old", false)
	if got := s.query("SELECT count(*) FROM worktree WHERE name = 'b-gone'"); got != "1" {
		t.Errorf("b-gone has %s worktrees, want its one: prune asked about it", got)
	}
}

// A second Ctrl-C during an answer stops watching its run, which goes on
// in wispd, says so as wisp archive would, and ends prune, exit 1.
func TestASecondCtrlCDuringAnAnswerSaysTheRunGoesOn(t *testing.T) {
	s := pruneSandbox(t)

	w := s.startWithInput([]string{pauseArchive("snapshot")}, "a\nr\n", "prune", "--yes")
	pause := s.waitForPause()
	w.signal(os.Interrupt)
	s.WaitFor("the archive to be cancelled", func() bool {
		return s.query("SELECT cancel FROM workflow_run WHERE workflow = 'archive'") == "1"
	})
	w.signal(os.Interrupt)
	out, code := w.wait()
	display := s.query("SELECT display_id FROM workflow_run WHERE workflow = 'archive'")
	if want := "[s]kip? wisp: stopped watching; the run goes on: wisp workflow show " + display + "\n"; code != 1 || !strings.HasSuffix(out, want) {
		t.Errorf("exit %d, want 1, ending %q:\n%s", code, want, out)
	}
	os.Remove(pause)
	s.WaitFor("the archive to end", func() bool {
		return s.query("SELECT state FROM workflow_run WHERE workflow = 'archive'") == "cancelled"
	})
}
