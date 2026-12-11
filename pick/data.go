// Package pick is wisp pick, the task picker on prefix + s: tasks
// in status sections on the left, the selected one's agents on the right.
package pick

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	domainagent "wisp/lib/domain-agent/agent"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/git"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Agent is an agent pane of a worktree's session.
type Agent struct {
	PaneID     string
	TmuxPane   string
	Window     string // window name
	Status     status.Status
	Reason     string
	Since      time.Time
	Title      string
	Recap      string
	RecapAt    time.Time
	LastPrompt string
	LastReply  string
}

// Repo is one worktree of an item: a lone worktree has one, a task one
// per repo.
type Repo struct {
	Worktree *task.Worktree
	Branch   string
	Gone     bool // its worktree folder is gone
}

// Item is one row of the list: a session, holding a lone worktree or a
// task's worktrees.
type Item struct {
	Key       string // the tmux session name: repo/name, or the task name
	SessionID task.ID
	ParentID  task.ID // its parent task's id, "" for none
	Live      bool    // its tmux session is running
	Archived  bool
	Dormant   bool      // no session and nothing for 30 days
	Active    time.Time // last status change, focus or (with no session) commit
	Repos     []Repo
	Agents    []*Agent // most urgent first
	Created   time.Time
	About     string    // the task's one-line outcome
	Done      string    // why it is marked ready to remove; "" when not marked
	DoneAt    time.Time // when it was marked
}

// Status is the item's rolled-up status: None when it has no session or is
// archived, Idle for a running session with no agent reporting.
func (it *Item) Status() status.Status {
	if !it.Live || it.Archived {
		return status.None
	}
	if len(it.Agents) == 0 {
		return status.Idle
	}
	return it.Agents[0].Status
}

// Gone reports whether one of the item's worktrees is gone, so its
// session can't be started (resume refuses).
func (it *Item) Gone() bool {
	for _, r := range it.Repos {
		if r.Gone {
			return true
		}
	}
	return false
}

// Since is when the most urgent agent entered its status, or when the
// worktree was created.
func (it *Item) Since() time.Time {
	if len(it.Agents) > 0 && !it.Agents[0].Since.IsZero() {
		return it.Agents[0].Since
	}
	if !it.Active.IsZero() {
		return it.Active
	}
	return it.Created
}

// rollUp works out an item's last activity and whether it's dormant.
// Commits are read only for items with no session, since a running one
// can't be dormant and git is slow across many worktrees.
func rollUp(it *Item, now time.Time, lastCommit func(path string) time.Time) {
	var activity, commit time.Time
	for _, r := range it.Repos {
		if r.Worktree.LastActivity.After(activity) {
			activity = r.Worktree.LastActivity
		}
		if !it.Live {
			if c := lastCommit(r.Worktree.Path); c.After(commit) {
				commit = c
			}
		}
	}
	it.Active = activity
	if commit.After(it.Active) {
		it.Active = commit
	}
	it.Dormant = task.Dormant(now, task.DormantAfter, it.Live, activity, commit)
}

// commitCache keeps worktrees' last commit times for a few minutes, since
// the picker reloads every few seconds.
var commitCache = struct {
	sync.Mutex
	m map[string]cachedCommit
}{m: map[string]cachedCommit{}}

type cachedCommit struct {
	at, read time.Time
}

// LastCommit is when a worktree's HEAD was committed; zero when unknown.
func LastCommit(path string) time.Time {
	commitCache.Lock()
	c, ok := commitCache.m[path]
	commitCache.Unlock()
	if ok && time.Since(c.read) < 5*time.Minute {
		return c.at
	}
	var at time.Time
	if out, err := git.LastCommitUnix(path); err == nil {
		if n, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64); err == nil {
			at = time.Unix(n, 0)
		}
	}
	commitCache.Lock()
	commitCache.m[path] = cachedCommit{at, time.Now()}
	commitCache.Unlock()
	return at
}

// rank orders sections: needs you, done, working, idle, then the hidden
// ones (no session, archived).
func rank(s status.Status) int {
	switch s {
	case status.NeedsYou:
		return 0
	case status.Done:
		return 1
	case status.Working:
		return 2
	case status.Idle:
		return 3
	}
	return 4
}

// sortAgents puts the most urgent first; among needs you the longest
// waiting, otherwise the most recent change.
func sortAgents(as []*Agent) {
	sort.SliceStable(as, func(i, j int) bool { return agentLess(as[i], as[j]) })
}

func agentLess(a, b *Agent) bool {
	if rank(a.Status) != rank(b.Status) {
		return rank(a.Status) < rank(b.Status)
	}
	if a.Status == status.NeedsYou {
		return a.Since.Before(b.Since)
	}
	return a.Since.After(b.Since)
}

// Sort orders items by section, then as agents are ordered, then by name.
func Sort(items []*Item) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.Archived != b.Archived {
			return !a.Archived
		}
		ra, rb := rank(a.Status()), rank(b.Status())
		if ra != rb {
			return ra < rb
		}
		if !a.Since().Equal(b.Since()) {
			if a.Status() == status.NeedsYou {
				return a.Since().Before(b.Since())
			}
			return a.Since().After(b.Since())
		}
		return a.Key < b.Key
	})
}

// Load reads the items from wisp.db and tmux.
func Load(st *sqlite.Store) ([]*Item, error) {
	all, err := task.List(st)
	if err != nil {
		return nil, err
	}
	tasks, err := task.All(st.DB)
	if err != nil {
		return nil, err
	}
	names := map[task.ID]string{} // session id → tmux name
	// Read from session's table directly until the composer (stage 5)
	// replaces Load; pick may not import domain-session. The names match live tmux sessions, so the session's own
	// name is the one wanted.
	rows, err := st.DB.Query(`SELECT id, tmux_name FROM session`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return nil, err
		}
		names[task.ID(id)] = name
	}
	rows.Close()

	live := map[string]bool{}
	windows := map[string]string{} // window id → name
	if out, err := tmux.ListAllWindows("#{session_name}\t#{window_id}\t#{window_name}"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			f := strings.SplitN(line, "\t", 3)
			if len(f) == 3 {
				live[f[0]] = true
				windows[f[1]] = f[2]
			}
		}
	}

	bySession := map[task.ID]*Item{}
	var items []*Item
	for _, w := range all {
		it, ok := bySession[w.TaskID]
		if !ok {
			key := names[w.TaskID]
			if key == "" {
				key = w.SessionName()
			}
			it = &Item{Key: key, SessionID: w.TaskID, Live: live[key], Archived: true, Created: w.CreatedAt, About: tasks[w.TaskID].About, ParentID: tasks[w.TaskID].ParentID, Done: tasks[w.TaskID].DoneReason, DoneAt: tasks[w.TaskID].DoneAt}
			bySession[w.TaskID] = it
			items = append(items, it)
		}
		it.Repos = append(it.Repos, Repo{Worktree: w, Branch: Branch(w.Path), Gone: !worktree.IsWorktree(w.Path)})
		it.Archived = it.Archived && w.Archived
		if w.CreatedAt.After(it.Created) {
			it.Created = w.CreatedAt
		}
	}

	agents, err := domainagent.List(st)
	if err != nil {
		return nil, err
	}
	for _, a := range agents {
		it := bySession[task.ID(a.SessionID)]
		if it == nil || !it.Live {
			continue
		}
		name := windows[a.Window]
		if name == "" {
			name = a.Window
		}
		it.Agents = append(it.Agents, &Agent{
			PaneID: string(a.ID), TmuxPane: a.TmuxPane, Window: name, Status: status.Status(a.Status), Reason: a.Reason,
			Since: a.StatusSince, Title: a.Info.Title, Recap: a.Info.Recap, RecapAt: a.Info.RecapAt,
			LastPrompt: a.Info.LastPrompt, LastReply: a.Info.LastReply,
		})
	}
	now := time.Now()
	for _, it := range items {
		sortAgents(it.Agents)
		rollUp(it, now, LastCommit)
	}
	Sort(items)
	return items, nil
}

// Branch reads a worktree's current branch from its files, without git.
func Branch(worktree string) string {
	gitPath := filepath.Join(worktree, ".git")
	dir := gitPath
	if data, err := os.ReadFile(gitPath); err == nil {
		if d, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: "); ok {
			dir = d
			if !filepath.IsAbs(dir) { // worktree.useRelativePaths
				dir = filepath.Join(worktree, dir)
			}
		}
	}
	head, err := os.ReadFile(filepath.Join(dir, "HEAD"))
	if err != nil {
		return ""
	}
	h := strings.TrimSpace(string(head))
	if ref, ok := strings.CutPrefix(h, "ref: refs/heads/"); ok {
		return ref
	}
	if len(h) > 8 {
		return h[:8] // detached
	}
	return h
}

// aboutOrFallback is the text the list shows after a task's name: its
// outcome line, or with none the first agent's conversation title, dimmed.
func aboutOrFallback(it *Item) (text string, dimmed bool) {
	if it.About != "" {
		return it.About, false
	}
	if len(it.Agents) > 0 && it.Agents[0].Title != "" {
		return it.Agents[0].Title, true
	}
	return "", false
}
