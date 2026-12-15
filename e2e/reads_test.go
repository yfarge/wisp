package e2e

import (
	"flag"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"wisp/lib/testkit"
)

// reads.golden pins what wisp list and wisp info show for one fixture of
// tasks in every state, and picker.golden what the picker shows for it.
// They were one file, written from the c3adde7 build in Task 94, until
// stage 9 split its cases between them, each case as it was. After that
// each changes only in a commit that makes one of the composer's visible
// changes, stage 5's Decisions 9–14, stage 6's Decision 28 or stage 3f's
// revised Decision 12 (the picker's sub tasks), and only in the cases that
// Decision names: any other diff in it is a bug in the change.
//
// Every time the fixture records is fixed, or set relative to fixNow, the
// minute the fixture starts. Ages, which only the picker draws, come from
// relative times; dates, which only list and info print, from fixed ones.
// So the file is the same on every run and on every day. The one exception
// is Q's done mark: the picker shows its age and info its date, so it is
// relative, and the file holds its date as $DONE_AT.
//
// Decision 28's cases, named "runs: …", come last, from a second sandbox
// of their own (testkit.RunsFixture), so the first fixture's cases stay as they
// were (stage 6 preflight finding 6).

var updateReads = flag.Bool("update-reads", false, "write testdata/reads.golden from this build: only in a Decision's commit")

const readsGolden = "testdata/reads.golden"

// runsCases are Decision 28's list and info cases, after readCases.
var runsCases = []exitCase{
	{name: "runs: list", args: []string{"list"}},
	{name: "runs: info W", args: []string{"info", "W"}},
	{name: "runs: info V", args: []string{"info", "V"}},
}

// readCases are the list and info cases, in the file's order.
var readCases = []exitCase{
	{name: "list", args: []string{"list"}},
	{name: "list --all", args: []string{"list", "--all"}},
	{name: "list --json", args: []string{"list", "--json"}},
	{name: "list --all --json", args: []string{"list", "--all", "--json"}},
	{name: "info P", args: []string{"info", "P"}},
	{name: "info Q", args: []string{"info", "Q"}},
	{name: "info S", args: []string{"info", "S"}},
	{name: "info R", args: []string{"info", "R"}},
	{name: "info D", args: []string{"info", "D"}},
	{name: "info M", args: []string{"info", "M"}},
	{name: "info A", args: []string{"info", "A"}},
	{name: "info G", args: []string{"info", "G"}},
	{name: "info I", args: []string{"info", "I"}},
	{name: "info backend/old", args: []string{"info", "backend/old"}},
	{name: "info P/backend", args: []string{"info", "P/backend"}},
	{name: "info P/frontend", args: []string{"info", "P/frontend"}},
}

// doneAtToken replaces the date info prints for Q's done mark, which is
// relative to fixNow so the picker's age of it stays put.
func doneAtToken(text string, fixNow time.Time) string {
	date := fixNow.Add(-3 * time.Hour).UTC().Format("Jan 2 15:04")
	return strings.ReplaceAll(text, "(marked "+date+")", "(marked $DONE_AT)")
}

func TestReadsMatchTheGoldenFile(t *testing.T) {
	s := &sandbox{testkit.ReadSandbox(t)}
	fixNow := testkit.ReadsFixture(t, s.Sandbox)
	// Every case through wispd: the commands never open the store.
	s.CLIEnv = []string{"WISP_FORBID_STORE=1"}
	var got []string
	for _, c := range readCases {
		got = append(got, doneAtToken(s.runExitCase(c), fixNow))
	}

	second := &sandbox{testkit.ReadSandbox(t)}
	testkit.RunsFixture(t, second.Sandbox)
	second.CLIEnv = []string{"WISP_FORBID_STORE=1"}
	for _, c := range runsCases {
		got = append(got, second.runExitCase(c))
	}
	testkit.MatchGolden(t, readsGolden, *updateReads, got)
}

// workflow list and show print the runs fixture's V, whose owner has
// exited, as wispd sends it: interrupted, at checkout:backend, never
// reading the store.
func TestWorkflowReadsShowAnInterruptedRunAsWispdSendsIt(t *testing.T) {
	s := &sandbox{testkit.ReadSandbox(t)}
	testkit.RunsFixture(t, s.Sandbox)
	s.CLIEnv = []string{"WISP_FORBID_STORE=1"}

	out, stderr, code := s.WispSplit("workflow show", s.Home, nil, "", "workflow", "show", "aaaaaafs")
	if code != 0 || !strings.Contains(out, "state     interrupted\n") || !strings.Contains(out, "at        checkout:backend\n") {
		t.Errorf("workflow show aaaaaafs exited %d, want V interrupted at checkout:backend:\n%s%s", code, out, stderr)
	}
	out, stderr, code = s.WispSplit("workflow list", s.Home, nil, "", "workflow", "list")
	if code != 0 || !regexp.MustCompile(`(?m)^aaaaaafs +add +V +interrupted +checkout:backend `).MatchString(out) {
		t.Errorf("workflow list exited %d, want V's row interrupted at checkout:backend:\n%s%s", code, out, stderr)
	}
}

var updateListJSON = flag.Bool("update-list-json", false, "write testdata/list-json.golden, once, from stage 6's build")

const listJSONGolden = "testdata/list-json.golden"

// wisp list --json is for scripts: through wispd it prints the reads
// fixture byte for byte as stage 6's wisp did, reading the store itself.
func TestListJSONIsUnchanged(t *testing.T) {
	s := &sandbox{testkit.ReadSandbox(t)}
	testkit.ReadsFixture(t, s.Sandbox)
	stdout, stderr, code := s.WispSplit("list --json", s.Home, []string{"WISP_FORBID_STORE=1"}, "", "list", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("wisp list --json exited %d:\n%s", code, stderr)
	}
	got := s.Normalise(stdout)
	if *updateListJSON {
		if _, err := os.Stat(listJSONGolden); err == nil {
			t.Fatalf("%s exists: it holds stage 6's output, which doesn't change", listJSONGolden)
		}
		if err := os.WriteFile(listJSONGolden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(listJSONGolden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("wisp list --json differs from stage 6's:\n%s", testkit.UnifiedDiff(listJSONGolden, string(want), got))
	}
}
