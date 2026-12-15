package view_test

import (
	"reflect"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-platform-workflow/activity"
	wfrun "wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-setup/runs"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
)

var now = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

func ago(d time.Duration) time.Time { return now.Add(-d) }

const day = 24 * time.Hour

// newFacts is Facts with every map made and nothing in them.
func newFacts() view.Facts {
	return view.Facts{
		Tasks:         map[task.ID]task.Task{},
		Members:       map[task.ID][]worktree.ID{},
		Worktrees:     map[worktree.ID]worktree.Worktree{},
		OnDisk:        map[worktree.ID]bool{},
		OldLayout:     map[worktree.ID]bool{},
		Branches:      map[worktree.ID]string{},
		LastCommit:    map[worktree.ID]time.Time{},
		Sessions:      map[task.ID]session.Session{},
		Running:       map[string][]session.RunningWindow{},
		Ports:         map[task.ID]int{},
		Setup:         map[worktree.ID]runs.Probe{},
		Panes:         map[task.ID][]*status.Pane{},
		Conversations: map[agent.ID]agent.Info{},
		Runs:          map[task.ID]wfrun.Run{},
		RunOwners:     map[wfrun.ID]bool{},
	}
}

// addTask records a task whose id and name are name, in the folder
// /tasks/<name>, with a worktree of each repo inside it, on disk, made
// 40 days ago. It returns the worktrees' ids, in the order of repos.
func addTask(f view.Facts, name string, repos ...string) []worktree.ID {
	id := task.ID(name)
	f.Tasks[id] = task.Task{ID: id, Name: name, Folder: "/tasks/" + name}
	var ids []worktree.ID
	for _, repo := range repos {
		w := worktree.ID(name + "/" + repo)
		f.Worktrees[w] = worktree.Worktree{
			ID: w, Repo: "github.com/acme/" + repo, RepoName: repo, Name: name,
			Path: "/tasks/" + name + "/" + repo, CreatedAt: ago(40 * day),
		}
		f.OnDisk[w] = true
		f.Members[id] = append(f.Members[id], w)
		ids = append(ids, w)
	}
	return ids
}

// run starts the task's tmux session, named after it, with one window.
func run(f view.Facts, name string) {
	f.Running[name] = append(f.Running[name], session.RunningWindow{ID: "@" + name, Index: 0, Name: "shell"})
}

// addPane registers a pane reporting s since since in the task's session.
func addPane(f view.Facts, name, paneID string, s status.Status, since time.Time) *status.Pane {
	p := &status.Pane{ID: pane.ID(paneID), SessionID: qid.Qid(name), Window: "@" + name, Agent: "claude", Status: s, StatusSince: since, AgentID: agent.ID("agent-" + paneID)}
	f.Panes[task.ID(name)] = append(f.Panes[task.ID(name)], p)
	return p
}

// item finds the Item of the task called name.
func item(t *testing.T, items []view.Item, name string) view.Item {
	t.Helper()
	for _, it := range items {
		if it.Name == name {
			return it
		}
	}
	t.Fatalf("no item for %s in %d items", name, len(items))
	return view.Item{}
}

func one(t *testing.T, f view.Facts) view.Item {
	t.Helper()
	items := view.Assemble(f, now)
	if len(items) != 1 {
		t.Fatalf("got %d items, want 1", len(items))
	}
	return items[0]
}

func panesOf(it view.Item) []string {
	out := []string{}
	for _, a := range it.Agents {
		out = append(out, a.Pane)
	}
	return out
}

func TestDormant(t *testing.T) {
	cases := map[string]struct {
		build func(f view.Facts)
		want  bool
	}{
		"running": {func(f view.Facts) {
			w := addTask(f, "a", "backend")
			f.Worktrees[w[0]] = touched(f.Worktrees[w[0]], ago(40*day))
			run(f, "a")
		}, false},
		"stopped, 31 days untouched": {func(f view.Facts) {
			w := addTask(f, "a", "backend")
			f.Worktrees[w[0]] = touched(f.Worktrees[w[0]], ago(31*day))
		}, true},
		"a commit 1 day old": {func(f view.Facts) {
			w := addTask(f, "a", "backend")
			f.Worktrees[w[0]] = touched(f.Worktrees[w[0]], ago(40*day))
			f.LastCommit[w[0]] = ago(day)
		}, false},
		"archived": {func(f view.Facts) {
			w := addTask(f, "a", "backend")
			r := touched(f.Worktrees[w[0]], ago(40*day))
			r.Archived = true
			f.Worktrees[w[0]] = r
		}, false},
		"nothing known": {func(f view.Facts) {
			addTask(f, "a", "backend")
		}, false},
		// Decision 9: an archived worktree's commit counts.
		"an archived worktree's recent commit beside one untouched for 40 days": {func(f view.Facts) {
			w := addTask(f, "a", "backend", "frontend")
			back := touched(f.Worktrees[w[0]], ago(40*day))
			back.Archived = true
			f.Worktrees[w[0]] = back
			f.LastCommit[w[0]] = ago(day)
			f.Worktrees[w[1]] = touched(f.Worktrees[w[1]], ago(40*day))
			f.LastCommit[w[1]] = ago(40 * day)
		}, false},
	}
	for name, c := range cases {
		f := newFacts()
		c.build(f)
		if got := one(t, f).Dormant; got != c.want {
			t.Errorf("%s: Dormant = %v, want %v", name, got, c.want)
		}
	}
}

func touched(w worktree.Worktree, at time.Time) worktree.Worktree {
	w.LastActivity = at
	return w
}

// Decision 10: gone follows the folder, not the missing flag import
// recorded.
func TestAWorktreeIsGoneWhenItsFolderHasNoGit(t *testing.T) {
	cases := map[string]struct {
		onDisk, missing bool
		want            bool
	}{
		"no .git":                      {onDisk: false, want: true},
		"missing recorded, .git there": {onDisk: true, missing: true, want: false},
		"there":                        {onDisk: true, want: false},
	}
	for name, c := range cases {
		f := newFacts()
		w := addTask(f, "a", "backend", "frontend")
		r := f.Worktrees[w[0]]
		r.Missing = c.missing
		f.Worktrees[w[0]] = r
		f.OnDisk[w[0]] = c.onDisk
		it := one(t, f)
		if it.Gone != c.want || it.Repos[0].Gone != c.want {
			t.Errorf("%s: Gone = %v, repo's = %v, want %v", name, it.Gone, it.Repos[0].Gone, c.want)
		}
		if it.Repos[1].Gone {
			t.Errorf("%s: the other repo is gone", name)
		}
	}
}

// Decision 11.
func TestAgentsAreMostUrgentFirst(t *testing.T) {
	f := newFacts()
	addTask(f, "a", "backend")
	run(f, "a")
	addPane(f, "a", "working", status.Working, ago(time.Minute))
	addPane(f, "a", "needs-older", status.NeedsYou, ago(2*time.Hour))
	addPane(f, "a", "needs-newer", status.NeedsYou, ago(time.Hour))
	addPane(f, "a", "done", status.Done, ago(3*time.Hour))
	got := panesOf(one(t, f))
	want := []string{"needs-older", "needs-newer", "done", "working"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("agents %v, want %v", got, want)
	}
}

// Decision 12: pane rows left with a status after tmux died show nothing.
func TestAStoppedTaskHasNoAgents(t *testing.T) {
	f := newFacts()
	addTask(f, "a", "backend")
	addPane(f, "a", "left", status.Done, ago(time.Hour))
	it := one(t, f)
	if len(it.Agents) != 0 || it.Attention != "" {
		t.Errorf("agents %v, attention %q; want none and \"\"", panesOf(it), it.Attention)
	}
	if it.Live || len(it.Windows) != 0 {
		t.Errorf("Live %v, windows %v; want false and none", it.Live, it.Windows)
	}
}

func TestAttention(t *testing.T) {
	cases := map[string]struct {
		build   func(f view.Facts)
		want    string
		urgency int
	}{
		"archived": {func(f view.Facts) {
			w := addTask(f, "a", "backend")
			r := f.Worktrees[w[0]]
			r.Archived = true
			f.Worktrees[w[0]] = r
			run(f, "a")
			addPane(f, "a", "p", status.NeedsYou, ago(time.Hour))
		}, "", 4},
		"not running": {func(f view.Facts) {
			addTask(f, "a", "backend")
		}, "", 4},
		"running with no agents": {func(f view.Facts) {
			addTask(f, "a", "backend")
			run(f, "a")
		}, "idle", 3},
		"agents done and working": {func(f view.Facts) {
			addTask(f, "a", "backend")
			run(f, "a")
			addPane(f, "a", "w", status.Working, ago(time.Minute))
			addPane(f, "a", "d", status.Done, ago(time.Hour))
		}, "done", 1},
		"an agent needs you": {func(f view.Facts) {
			addTask(f, "a", "backend")
			run(f, "a")
			addPane(f, "a", "w", status.Working, ago(time.Minute))
			addPane(f, "a", "n", status.NeedsYou, ago(time.Hour))
		}, "needs_you", 0},
	}
	for name, c := range cases {
		f := newFacts()
		c.build(f)
		it := one(t, f)
		if it.Attention != c.want || it.Urgency != c.urgency {
			t.Errorf("%s: attention %q, urgency %d; want %q, %d", name, it.Attention, it.Urgency, c.want, c.urgency)
		}
	}
}

func TestSince(t *testing.T) {
	cases := map[string]struct {
		build func(f view.Facts)
		want  time.Time
	}{
		"the first agent's": {func(f view.Facts) {
			w := addTask(f, "a", "backend")
			f.Worktrees[w[0]] = touched(f.Worktrees[w[0]], ago(time.Minute))
			run(f, "a")
			addPane(f, "a", "w", status.Working, ago(10*time.Minute))
			addPane(f, "a", "n", status.NeedsYou, ago(time.Hour))
		}, ago(time.Hour)},
		"an agent with no since: the activity": {func(f view.Facts) {
			w := addTask(f, "a", "backend")
			f.Worktrees[w[0]] = touched(f.Worktrees[w[0]], ago(time.Minute))
			run(f, "a")
			addPane(f, "a", "w", status.Working, time.Time{})
		}, ago(time.Minute)},
		"the newest activity": {func(f view.Facts) {
			w := addTask(f, "a", "backend", "frontend")
			f.Worktrees[w[0]] = touched(f.Worktrees[w[0]], ago(3*day))
			f.Worktrees[w[1]] = touched(f.Worktrees[w[1]], ago(2*day))
			f.LastCommit[w[0]] = ago(4 * day)
		}, ago(2 * day)},
		"a newer commit": {func(f view.Facts) {
			w := addTask(f, "a", "backend", "frontend")
			f.Worktrees[w[0]] = touched(f.Worktrees[w[0]], ago(3*day))
			f.LastCommit[w[1]] = ago(day)
		}, ago(day)},
		"neither: the newest worktree's created": {func(f view.Facts) {
			w := addTask(f, "a", "backend", "frontend")
			r := f.Worktrees[w[1]]
			r.CreatedAt = ago(5 * day)
			f.Worktrees[w[1]] = r
		}, ago(5 * day)},
		"no worktrees": {func(f view.Facts) {
			addTask(f, "a")
		}, time.Time{}},
		// Gather reads commits only for tasks not running: one in Facts
		// for a running task is ignored.
		"running, no agents: the activity, not a commit": {func(f view.Facts) {
			w := addTask(f, "a", "backend")
			f.Worktrees[w[0]] = touched(f.Worktrees[w[0]], ago(3*day))
			f.LastCommit[w[0]] = ago(day)
			run(f, "a")
		}, ago(3 * day)},
	}
	for name, c := range cases {
		f := newFacts()
		c.build(f)
		if got := one(t, f).Since; !got.Equal(c.want) {
			t.Errorf("%s: Since = %v, want %v", name, got, c.want)
		}
	}
}

func TestLineIsTheOutcomeElseTheFirstAgentsTitle(t *testing.T) {
	cases := map[string]struct {
		outcome string
		titles  map[string]string // pane → its conversation's title; panes are working, then needs you
		live    bool
		want    string
		isTitle bool
	}{
		"the outcome":                   {outcome: "ship it", titles: map[string]string{"n": "fix the bug"}, live: true, want: "ship it"},
		"the most urgent agent's title": {titles: map[string]string{"w": "later", "n": "fix the bug"}, live: true, want: "fix the bug", isTitle: true},
		"a first agent with no title":   {titles: map[string]string{"w": "later", "n": ""}, live: true, want: ""},
		"stopped: no agents, no title":  {titles: map[string]string{"n": "fix the bug"}, want: ""},
		"nothing":                       {live: true, want: ""},
	}
	for name, c := range cases {
		f := newFacts()
		addTask(f, "a", "backend")
		tk := f.Tasks["a"]
		tk.About = c.outcome
		f.Tasks["a"] = tk
		if c.live {
			run(f, "a")
		}
		for _, p := range []string{"w", "n"} {
			title, ok := c.titles[p]
			if !ok {
				continue
			}
			s := status.Working
			if p == "n" {
				s = status.NeedsYou
			}
			pane := addPane(f, "a", p, s, ago(time.Hour))
			f.Conversations[pane.AgentID] = agent.Info{Title: title}
		}
		it := one(t, f)
		if it.Outcome != c.outcome || it.Line != c.want || it.LineIsTitle != c.isTitle {
			t.Errorf("%s: outcome %q, line %q (title %v); want %q, %q (%v)", name, it.Outcome, it.Line, it.LineIsTitle, c.outcome, c.want, c.isTitle)
		}
	}
}

// Decision 6: archived last; then status.Before on attention and since;
// then name.
func TestItemsSortLikeThePicker(t *testing.T) {
	f := newFacts()
	busy := func(name string, s status.Status, since time.Time) {
		addTask(f, name, "backend")
		run(f, name)
		addPane(f, name, name, s, since)
	}
	w := addTask(f, "aaa-archived", "backend")
	r := f.Worktrees[w[0]]
	r.Archived = true
	f.Worktrees[w[0]] = r
	busy("working-old", status.Working, ago(2*time.Hour))
	busy("working-new", status.Working, ago(time.Hour))
	busy("done", status.Done, ago(time.Hour))
	busy("needs-new", status.NeedsYou, ago(time.Hour))
	busy("needs-old", status.NeedsYou, ago(2*time.Hour))
	addTask(f, "idle", "backend")
	run(f, "idle")
	addTask(f, "stopped-b", "backend")
	addTask(f, "stopped-a", "backend")

	var got []string
	for _, it := range view.Assemble(f, now) {
		got = append(got, it.Name)
	}
	want := []string{"needs-old", "needs-new", "done", "working-new", "working-old", "idle", "stopped-a", "stopped-b", "aaa-archived"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order %v\nwant  %v", got, want)
	}
}

func TestSetupRow(t *testing.T) {
	started, finished := ago(2*time.Hour), ago(time.Hour)
	exit := func(n int) *int { return &n }
	done := func(code int, hashes map[string]string) *runs.Run {
		return &runs.Run{ID: qidtest.ID[qid.SetupRun](7), StartedAt: started, FinishedAt: &finished, ExitCode: exit(code), LogPath: "/logs/setup.log", LockfileHashes: hashes}
	}
	unfinished := &runs.Run{ID: qidtest.ID[qid.SetupRun](8), StartedAt: started, LogPath: "/logs/now.log"}
	old := map[string]string{"uv.lock": "old"}
	cases := map[string]struct {
		probe    runs.Probe
		window   string // a window open in the task's session
		oldStyle bool   // the worktree is the task's folder: the old layout
		want     view.SetupRow
	}{
		"no run": {want: view.SetupRow{State: "not run"}},
		"succeeded, hashes unchanged": {
			probe: runs.Probe{Latest: done(0, old), LastSuccess: done(0, old), Hashes: old},
			want:  view.SetupRow{State: "succeeded", StartedAt: started, FinishedAt: finished, Log: "/logs/setup.log"},
		},
		"succeeded with changed hashes": {
			probe: runs.Probe{Latest: done(0, old), LastSuccess: done(0, old), Hashes: map[string]string{"uv.lock": "new"}},
			want:  view.SetupRow{State: "succeeded", Stale: true, Rerun: true, StartedAt: started, FinishedAt: finished, Log: "/logs/setup.log"},
		},
		"failed": {
			probe: runs.Probe{Latest: done(3, nil)},
			want:  view.SetupRow{State: "failed", Failed: true, Rerun: true, StartedAt: started, FinishedAt: finished, ExitCode: 3, Log: "/logs/setup.log"},
		},
		// Decision 13: running, so not rerun, even when stale.
		"unfinished with its window open, stale": {
			probe:  runs.Probe{Latest: unfinished, LastSuccess: done(0, old), Hashes: map[string]string{"uv.lock": "new"}},
			window: "backend:setup",
			want:   view.SetupRow{State: "running", Running: true, Stale: true, StartedAt: started, Log: "/logs/now.log"},
		},
		"unfinished, another repo's window open": {
			probe:  runs.Probe{Latest: unfinished},
			window: "frontend:setup",
			want:   view.SetupRow{State: "died", Failed: true, Rerun: true, StartedAt: started, Log: "/logs/now.log"},
		},
		"unfinished, old layout, its setup window open": {
			probe:    runs.Probe{Latest: unfinished},
			window:   "setup",
			oldStyle: true,
			want:     view.SetupRow{State: "running", Running: true, StartedAt: started, Log: "/logs/now.log"},
		},
		"unfinished, locked": {
			probe: runs.Probe{Latest: unfinished, Locked: true},
			want:  view.SetupRow{State: "running", Running: true, StartedAt: started, Log: "/logs/now.log"},
		},
		"unfinished, neither": {
			probe: runs.Probe{Latest: unfinished},
			want:  view.SetupRow{State: "died", Failed: true, Rerun: true, StartedAt: started, Log: "/logs/now.log"},
		},
	}
	for name, c := range cases {
		f := newFacts()
		w := addTask(f, "a", "backend")
		if c.oldStyle {
			tk := f.Tasks["a"]
			tk.Folder = f.Worktrees[w[0]].Path
			f.Tasks["a"] = tk
		}
		f.Setup[w[0]] = c.probe
		run(f, "a")
		if c.window != "" {
			f.Running["a"] = append(f.Running["a"], session.RunningWindow{ID: "@9", Index: 1, Name: c.window})
		}
		if got := one(t, f).Repos[0].Setup; !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, c.want)
		}
	}
}

func TestPorts(t *testing.T) {
	f := newFacts()
	addTask(f, "a", "backend")
	addTask(f, "b", "backend")
	f.Ports["a"] = 3
	items := view.Assemble(f, now)
	a, b := item(t, items, "a"), item(t, items, "b")
	if a.Number != 3 || a.PortFirst != 20030 || a.PortLast != 20039 {
		t.Errorf("a: number %d, ports %d–%d; want 3, 20030–20039", a.Number, a.PortFirst, a.PortLast)
	}
	if b.Number != 0 || b.PortFirst != 0 || b.PortLast != 0 {
		t.Errorf("b: number %d, ports %d–%d; want 0s", b.Number, b.PortFirst, b.PortLast)
	}
}

func TestSubTasksAreDirectAndNamed(t *testing.T) {
	f := newFacts()
	child := func(id, name string, parent task.ID) {
		f.Tasks[task.ID(id)] = task.Task{ID: task.ID(id), Name: name, ParentID: parent}
	}
	child("p", "parent", "")
	// Ids sort the other way from names: the names come sorted.
	child("1", "zed", "p")
	child("2", "amy", "p")
	child("3", "grandchild", "1")
	child("4", "orphan", "gone")
	child("a", "cycle-a", "b")
	child("b", "cycle-b", "a")
	// A task that is its own parent names itself both ways, as info did
	// before Items.
	child("s", "self", "s")

	items := view.Assemble(f, now)
	if len(items) != 8 {
		t.Fatalf("got %d items, want 8", len(items))
	}
	cases := []struct {
		name, parentID, parent string
		subTasks               []string
	}{
		{"parent", "", "", []string{"amy", "zed"}},
		{"zed", "p", "parent", []string{"grandchild"}},
		{"amy", "p", "parent", []string{}},
		{"grandchild", "1", "zed", []string{}},
		{"orphan", "gone", "", []string{}},
		{"cycle-a", "b", "cycle-b", []string{"cycle-b"}},
		{"cycle-b", "a", "cycle-a", []string{"cycle-a"}},
		{"self", "s", "self", []string{"self"}},
	}
	for _, c := range cases {
		it := item(t, items, c.name)
		if it.ParentID != c.parentID || it.Parent != c.parent || !reflect.DeepEqual(it.SubTasks, c.subTasks) {
			t.Errorf("%s: parent %q (%q), sub tasks %v; want %q (%q), %v", c.name, it.Parent, it.ParentID, it.SubTasks, c.parent, c.parentID, c.subTasks)
		}
	}
}

// Decision 7: liveness is by the session's tmux name, the task's name
// when it has no session row.
func TestSessionNameFallsBackToTheTaskName(t *testing.T) {
	f := newFacts()
	addTask(f, "a", "backend")
	addTask(f, "b", "backend")
	addTask(f, "c", "backend")
	f.Sessions["a"] = session.Session{ID: "a", Key: "a", Name: "a-tmux"}
	run(f, "a") // a session named a isn't a's
	run(f, "a-tmux")
	run(f, "b")
	items := view.Assemble(f, now)
	cases := []struct {
		name, session string
		live          bool
	}{
		{"a", "a-tmux", true},
		{"b", "b", true},
		{"c", "c", false},
	}
	for _, c := range cases {
		it := item(t, items, c.name)
		if it.Session != c.session || it.Live != c.live {
			t.Errorf("%s: session %q, live %v; want %q, %v", c.name, it.Session, it.Live, c.session, c.live)
		}
	}
}

// Finding 31: an agent's window is named from any running session's
// windows, as the picker does today.
func TestWindowsAndAgentWindowNames(t *testing.T) {
	f := newFacts()
	addTask(f, "a", "backend")
	addTask(f, "b", "backend")
	f.Running["a"] = []session.RunningWindow{{ID: "@1", Index: 0, Name: "shell"}, {ID: "@2", Index: 1, Name: "claude"}}
	f.Running["elsewhere"] = []session.RunningWindow{{ID: "@9", Index: 0, Name: "moved"}}
	for _, p := range []struct{ id, window string }{{"own", "@2"}, {"moved", "@9"}, {"closed", "@7"}} {
		pane := addPane(f, "a", p.id, status.Working, ago(time.Hour))
		pane.Window = p.window
	}
	addPane(f, "b", "stopped", status.Working, ago(time.Hour))

	items := view.Assemble(f, now)
	a := item(t, items, "a")
	wantWindows := []view.WindowRow{{Index: 0, Name: "shell"}, {Index: 1, Name: "claude"}}
	if !reflect.DeepEqual(a.Windows, wantWindows) {
		t.Errorf("windows %+v, want %+v", a.Windows, wantWindows)
	}
	got := map[string]string{}
	for _, ag := range a.Agents {
		got[ag.Pane] = ag.Window
	}
	want := map[string]string{"own": "claude", "moved": "moved", "closed": "@7"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("agent windows %v, want %v", got, want)
	}
	if b := item(t, items, "b"); len(b.Windows) != 0 || len(b.Agents) != 0 {
		t.Errorf("stopped b: windows %+v, agents %v; want none", b.Windows, panesOf(b))
	}
}

func TestAnAgentCarriesItsPaneAndConversation(t *testing.T) {
	f := newFacts()
	addTask(f, "a", "backend")
	run(f, "a")
	p := addPane(f, "a", "agent", status.NeedsYou, ago(time.Hour))
	p.TmuxPane, p.Reason = "%5", status.ReasonApproval
	f.Conversations[p.AgentID] = agent.Info{Title: "fix it", Recap: "fixed half", RecapAt: ago(time.Minute), LastPrompt: "go on", LastReply: "done half"}
	setup := addPane(f, "a", "setup", status.Working, ago(2*time.Hour))
	setup.Agent, setup.AgentID = "setup", ""
	f.Conversations[""] = agent.Info{Title: "no one's"}

	it := one(t, f)
	want := []view.AgentRow{
		{Pane: "agent", TmuxPane: "%5", Window: "shell", Harness: "claude", Status: "needs_you", Reason: "approval",
			Glyph: "!", Said: "needs you (approval)", Since: ago(time.Hour),
			Title: "fix it", Recap: "fixed half", RecapAt: ago(time.Minute), LastPrompt: "go on", LastReply: "done half"},
		{Pane: "setup", Window: "shell", Harness: "setup", Status: "working", Glyph: "●", Said: "working", Since: ago(2 * time.Hour)},
	}
	if !reflect.DeepEqual(it.Agents, want) {
		t.Errorf("agents\n got %+v\nwant %+v", it.Agents, want)
	}
}

// Each agent carries its status's glyph and words, as status.Glyph and
// status.Describe give them, so no UI needs status to draw it.
func TestAssembleGivesEachAgentItsGlyphAndWords(t *testing.T) {
	f := newFacts()
	addTask(f, "a", "backend")
	run(f, "a")
	for _, p := range []struct {
		id     string
		s      status.Status
		reason string
	}{
		{"approval", status.NeedsYou, status.ReasonApproval},
		{"asking", status.NeedsYou, status.ReasonQuestion},
		{"failed", status.NeedsYou, status.ReasonFailed},
		{"done", status.Done, ""},
		{"working", status.Working, ""},
		{"idle", status.Idle, ""},
	} {
		addPane(f, "a", p.id, p.s, ago(time.Minute)).Reason = p.reason
	}
	want := map[string][2]string{
		"approval": {"!", "needs you (approval)"},
		"asking":   {"?", "needs you (question)"},
		"failed":   {"✗", "needs you (failed)"},
		"done":     {"✓", "done"},
		"working":  {"●", "working"},
		"idle":     {"", "idle"},
	}
	got := map[string][2]string{}
	for _, a := range one(t, f).Agents {
		got[a.Pane] = [2]string{a.Glyph, a.Said}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("glyph and words by pane\n got %q\nwant %q", got, want)
	}
}

func TestReposAreByRepoThenNameWithTheirFacts(t *testing.T) {
	f := newFacts()
	w := addTask(f, "a", "frontend", "backend")
	f.Branches[w[0]] = "feat/front"
	f.Branches[w[1]] = "feat/back"
	r := f.Worktrees[w[0]]
	r.Archived = true
	f.Worktrees[w[0]] = r
	// A second backend worktree, named before the first.
	extra := worktree.ID("a/backend-2")
	f.Worktrees[extra] = worktree.Worktree{ID: extra, Repo: "github.com/acme/backend", RepoName: "backend", Name: "0-first", Path: "/tasks/a/backend-2", CreatedAt: ago(day)}
	f.OnDisk[extra] = true
	f.Members["a"] = append(f.Members["a"], extra)

	it := one(t, f)
	var names []string
	for _, r := range it.Repos {
		names = append(names, r.Repo+"/"+r.Name)
	}
	if want := []string{"backend/0-first", "backend/a", "frontend/a"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("repos %v, want %v", names, want)
	}
	front := it.Repos[2]
	wantFront := view.RepoRow{
		ID: "a/frontend", Repo: "frontend", RepoURL: "github.com/acme/frontend", Name: "a", Address: "a/frontend",
		Path: "/tasks/a/frontend", Branch: "feat/front", Created: ago(40 * day), Archived: true,
		Setup: view.SetupRow{State: "not run"},
	}
	if !reflect.DeepEqual(front, wantFront) {
		t.Errorf("frontend\n got %+v\nwant %+v", front, wantFront)
	}
	if it.Archived {
		t.Error("a task with one archived worktree of three is archived")
	}
}

func TestTheTasksOwnFields(t *testing.T) {
	f := newFacts()
	addTask(f, "a", "backend")
	f.Tasks["a"] = task.Task{ID: "a", Name: "a", Folder: "/tasks/a", About: "ship it", DoneReason: "merged", DoneAt: ago(3 * time.Hour)}
	it := one(t, f)
	if it.ID != "a" || it.Name != "a" || it.Folder != "/tasks/a" || it.Outcome != "ship it" || it.DoneReason != "merged" || !it.DoneAt.Equal(ago(3*time.Hour)) {
		t.Errorf("got %+v", it)
	}
}

func TestOldLayoutPerRepoAndPerTask(t *testing.T) {
	f := newFacts()
	w := addTask(f, "a", "backend", "frontend")
	f.OldLayout[w[0]] = true
	addTask(f, "b", "backend")
	items := view.Assemble(f, now)
	a, b := item(t, items, "a"), item(t, items, "b")
	if !a.OldLayout || !a.Repos[0].OldLayout || a.Repos[1].OldLayout {
		t.Errorf("a: old layout %v, repos %v and %v; want true, true, false", a.OldLayout, a.Repos[0].OldLayout, a.Repos[1].OldLayout)
	}
	if b.OldLayout || b.Repos[0].OldLayout {
		t.Errorf("b: old layout %v, repo %v; want false", b.OldLayout, b.Repos[0].OldLayout)
	}
}

// Decision 6: every task, a task with no worktree included.
func TestEveryTaskHasAnItem(t *testing.T) {
	f := newFacts()
	addTask(f, "a", "backend")
	addTask(f, "b", "backend", "frontend")
	addTask(f, "empty")
	items := view.Assemble(f, now)
	if len(items) != 3 {
		t.Fatalf("got %d items, want 3", len(items))
	}
	e := item(t, items, "empty")
	if len(e.Repos) != 0 || e.Archived || e.Gone || e.Dormant || e.Live {
		t.Errorf("empty: %+v", e)
	}
	if b := item(t, items, "b"); len(b.Repos) != 2 {
		t.Errorf("b has %d repos, want 2", len(b.Repos))
	}
}

// Review Focus 4: a fact whose task has no row adds nothing, and a member
// whose worktree has no row is left out.
func TestAssembleIgnoresFactsOfUnknownTasks(t *testing.T) {
	f := newFacts()
	addTask(f, "a", "backend")
	run(f, "a")
	f.Members["a"] = append(f.Members["a"], "a/no-row")

	ghost := addTask(f, "ghost", "backend")
	delete(f.Tasks, "ghost")
	f.Ports["ghost"] = 4
	f.Sessions["ghost"] = session.Session{ID: "ghost", Key: "ghost", Name: "ghost"}
	run(f, "ghost")
	addPane(f, "ghost", "p", status.NeedsYou, ago(time.Hour))
	f.Setup[ghost[0]] = runs.Probe{Latest: &runs.Run{StartedAt: ago(time.Hour)}}

	it := one(t, f)
	if it.Name != "a" || len(it.Repos) != 1 || it.Repos[0].ID != "a/backend" {
		t.Errorf("got %s with repos %+v; want a with a/backend only", it.Name, it.Repos)
	}
	if it.Attention != "idle" || len(it.Agents) != 0 || it.Number != 0 {
		t.Errorf("a took the ghost's facts: %+v", it)
	}
}

func TestAssembleIsDeterministic(t *testing.T) {
	f := newFacts()
	for _, name := range []string{"e", "d", "c", "b", "a"} {
		w := addTask(f, name, "backend", "frontend")
		f.Worktrees[w[0]] = touched(f.Worktrees[w[0]], ago(day))
		run(f, name)
		addPane(f, name, name+"1", status.Working, ago(time.Hour))
		addPane(f, name, name+"2", status.Working, ago(time.Hour))
		addPane(f, name, name+"3", status.Done, ago(time.Hour))
	}
	addTask(f, "s1", "backend")
	addTask(f, "s2", "backend")
	f.Tasks["s1"] = task.Task{ID: "s1", Name: "s1", ParentID: "a"}
	f.Tasks["s2"] = task.Task{ID: "s2", Name: "s2", ParentID: "a"}
	first := view.Assemble(f, now)
	for range 20 {
		if got := view.Assemble(f, now); !reflect.DeepEqual(got, first) {
			t.Fatalf("Assemble gave a different result:\n%+v\nthen\n%+v", first, got)
		}
	}
}

// A task's unfinished run, as run's rules say where it stands: a running
// or undoing run whose owner has stopped is interrupted (run.Interrupted).
// No run is the zero RunRow.
func TestRunRow(t *testing.T) {
	updated := ago(time.Hour)
	acts := []activity.Row{
		{Seq: 1, Name: "records", Kind: activity.Local, State: activity.Done},
		{Seq: 2, Name: "trash:backend", Kind: activity.Checked, State: activity.Started},
		{Seq: 3, Name: "branch:backend", Kind: activity.Checked, State: activity.Pending},
	}
	owner := wfrun.Owner{PID: 4242, Started: "Fri Dec 11 10:00:00 2026"}
	withRun := func(state wfrun.State, o wfrun.Owner, reason string, parkedSeq int) *wfrun.Run {
		return &wfrun.Run{
			ID: "qid::run:01937000-0000-7000-8000-000000000001", DisplayID: "run12345", Workflow: "remove",
			TaskID: "a", Task: "a", State: state, Owner: o, Reason: reason, ParkedSeq: parkedSeq,
			StartedAt: ago(2 * time.Hour), UpdatedAt: updated, Activities: acts,
		}
	}
	row := func(state, activity, reason string) view.RunRow {
		return view.RunRow{ID: "qid::run:01937000-0000-7000-8000-000000000001", DisplayID: "run12345", Workflow: "remove",
			State: state, Activity: activity, Reason: reason, Since: updated}
	}
	cases := map[string]struct {
		run   *wfrun.Run
		alive bool // RunOwners' entry for the run
		want  view.RunRow
	}{
		"no run": {},
		"parked": {
			run:  withRun(wfrun.Parked, wfrun.Owner{}, "conflict: backend has changes", 2),
			want: row("parked", "trash:backend", "conflict: backend has changes"),
		},
		"running with a live owner": {
			run: withRun(wfrun.Running, owner, "", 0), alive: true,
			want: row("running", "trash:backend", ""),
		},
		"running with a dead owner": {
			run:  withRun(wfrun.Running, owner, "", 0),
			want: row("interrupted", "trash:backend", ""),
		},
		"undoing with a live owner": {
			run: withRun(wfrun.Undoing, owner, "", 0), alive: true,
			want: row("undoing", "trash:backend", ""),
		},
		"undoing with a dead owner": {
			run:  withRun(wfrun.Undoing, owner, "", 0),
			want: row("interrupted", "trash:backend", ""),
		},
		// A run with no owner (a wispd that restarted released it, and
		// the next hasn't claimed it yet, or an older build handed it off
		// to its wisp _run) reads as interrupted, as the engine reads it.
		// A run that has just started is owned by the wispd that runs it,
		// so it doesn't.
		"running with no owner": {
			run:  withRun(wfrun.Running, wfrun.Owner{}, "", 0),
			want: row("interrupted", "trash:backend", ""),
		},
	}
	for name, c := range cases {
		f := newFacts()
		addTask(f, "a", "backend")
		if c.run != nil {
			f.Runs["a"] = *c.run
			f.RunOwners[c.run.ID] = c.alive
		}
		if got := one(t, f).Run; !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, c.want)
		}
	}

	// A run of a task with no row is ignored.
	f := newFacts()
	addTask(f, "a", "backend")
	ghost := withRun(wfrun.Parked, wfrun.Owner{}, "conflict", 2)
	ghost.TaskID, ghost.Task = "ghost", "ghost"
	f.Runs["ghost"] = *ghost
	if it := one(t, f); it.Name != "a" || it.Run != (view.RunRow{}) {
		t.Errorf("got %s with run %+v; want a with none", it.Name, it.Run)
	}
}
