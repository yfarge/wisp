package view

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/conversation"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-setup/ports"
	"wisp/lib/domain-setup/runs"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/members"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
)

// The caches' windows (Decision 5), and how many git commands run at once
// (Decision 3).
const (
	commitsFor = 5 * time.Minute
	setupFor   = 3 * time.Second
	gitAtOnce  = 8
)

// Composer gathers Facts. It holds the caches (Decision 5); keep one for
// as long as its caller reads again, as wispd does for its life.
type Composer struct {
	// Report, when not nil, is told each error Gather reads past rather
	// than fails on: today, tmux's, which reads as nothing running. nil
	// drops them.
	Report func(error)

	st       *sqlite.Store
	tasksDir func() string

	// How Gather tells the time, reads git and the setup files, and asks
	// whether a run's owner still runs; tests replace them.
	now           func() time.Time
	alive         func(pid int, started string) (bool, error)
	lastCommit    func(path string) time.Time
	locked        func(worktree.ID) bool
	hashLockfiles func(dir string) map[string]string

	mu      sync.Mutex // held by Gather, which reads and writes the caches
	commits map[string]commitRead
	locks   map[worktree.ID]lockRead
	hashes  map[worktree.ID]hashRead
}

// commitRead is a worktree's last commit time, by its path, and when git
// was asked.
type commitRead struct{ at, read time.Time }

// lockRead is whether a process held a worktree's setup lock while run was
// its latest run, and when that was read. A newer run reads it again.
type lockRead struct {
	run    runs.ID
	locked bool
	read   time.Time
}

// hashRead is the hashes of the lockfiles in dir, the lockfiles' sizes and
// modified times they were hashed at, and when those were last looked at.
type hashRead struct {
	dir    string
	files  []fileStat
	hashes map[string]string
	read   time.Time
}

// fileStat is a lockfile's size and modified time; the zero fileStat when
// there's no such file.
type fileStat struct {
	present bool
	size    int64
	mod     int64 // Unix nanoseconds
}

// New is a Composer over st, whose tasks' folders are in tasksDir.
func New(st *sqlite.Store, tasksDir string) *Composer {
	return Following(st, func() string { return tasksDir })
}

// Following is a Composer over st, whose tasks' folders are in the folder
// tasksDir gives at each Gather: wispd's, which follows config.toml.
func Following(st *sqlite.Store, tasksDir func() string) *Composer {
	return &Composer{
		st: st, tasksDir: tasksDir,
		now: time.Now, alive: process.Alive, lastCommit: func(p string) time.Time { return worktree.LastCommit(context.Background(), p) }, hashLockfiles: runs.LockfileHashes,
		locked:  func(id worktree.ID) bool { return runs.Locked(st, id) },
		commits: map[string]commitRead{},
		locks:   map[worktree.ID]lockRead{},
		hashes:  map[worktree.ID]hashRead{},
	}
}

// Gather reads every fact (Decision 3). Any database error fails it; tmux,
// git and file failures read as today (Decision 4), and a tmux error goes
// to Report.
//
// It makes every database read in one read-only transaction, then asks
// ps once per owner of an unfinished workflow run, then asks tmux once,
// then reads git and the files: each worktree's folder, branch and
// layout; the last commit of each worktree of a task whose session isn't
// running, at most 8 at a time; and the setup lock and lockfiles where
// runs' rules read them. Commit times are kept for 5 minutes, the
// setup lock and lockfile hashes for 3 seconds, and a lockfile is hashed
// again only when its size or modified time changed. When ctx is done
// between those stages, Gather returns its error.
func (c *Composer) Gather(ctx context.Context) (Facts, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	f := Facts{
		OnDisk:     map[worktree.ID]bool{},
		OldLayout:  map[worktree.ID]bool{},
		Branches:   map[worktree.ID]string{},
		LastCommit: map[worktree.ID]time.Time{},
	}
	if err := c.read(ctx, &f); err != nil {
		return Facts{}, err
	}
	if err := ctx.Err(); err != nil {
		return Facts{}, err
	}

	f.RunOwners = c.owners(f.Runs)
	if err := ctx.Err(); err != nil {
		return Facts{}, err
	}

	running, err := session.RunningContext(ctx)
	if err != nil {
		// tmux failing reads as nothing running, as it does today. A tmux
		// killed as ctx ended (wispd stopping, a request gone) didn't fail.
		running = map[string][]session.RunningWindow{}
		if c.Report != nil && ctx.Err() == nil {
			c.Report(err)
		}
	}
	f.Running = running
	if err := ctx.Err(); err != nil {
		return Facts{}, err
	}

	c.readFiles(&f)
	if err := ctx.Err(); err != nil {
		return Facts{}, err
	}
	return f, nil
}

// read runs readDB in a read-only transaction. SQLite begins that one
// deferred, so it doesn't take the write lock that the store's other
// transactions take as they begin, and a writer doesn't wait behind it.
func (c *Composer) read(ctx context.Context, f *Facts) error {
	tx, err := c.st.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // nothing was written
	return readDB(tx, f)
}

// readDB makes the database reads, in Gather's one read-only transaction.
// Its error names the read that failed.
func readDB(q sqlite.Tx, f *Facts) error {
	var err error
	if f.Tasks, err = task.All(q); err != nil {
		return fmt.Errorf("reading tasks: %w", err)
	}

	taskOf, err := members.All(q)
	if err != nil {
		return fmt.Errorf("reading task members: %w", err)
	}
	f.Members = map[task.ID][]worktree.ID{}
	for wid, tid := range taskOf {
		f.Members[tid] = append(f.Members[tid], wid)
	}
	for _, ids := range f.Members {
		slices.Sort(ids)
	}

	ws, err := worktree.List(q)
	if err != nil {
		return fmt.Errorf("reading worktrees: %w", err)
	}
	f.Worktrees = make(map[worktree.ID]worktree.Worktree, len(ws))
	ids := make([]worktree.ID, len(ws))
	for i, w := range ws {
		f.Worktrees[w.ID] = w
		ids[i] = w.ID
	}

	sessions, err := session.AllIn(q)
	if err != nil {
		return fmt.Errorf("reading sessions: %w", err)
	}
	f.Sessions = make(map[task.ID]session.Session, len(sessions))
	for _, s := range sessions {
		f.Sessions[task.ID(s.Key)] = s
	}

	numbers, err := ports.Numbers(q)
	if err != nil {
		return fmt.Errorf("reading task numbers: %w", err)
	}
	f.Ports = make(map[task.ID]int, len(numbers))
	for id, n := range numbers {
		f.Ports[task.ID(id)] = n
	}

	latest, err := runs.LatestFor(q, ids)
	if err != nil {
		return fmt.Errorf("reading setup runs: %w", err)
	}
	succeeded, err := runs.LatestSuccessFor(q, ids)
	if err != nil {
		return fmt.Errorf("reading successful setup runs: %w", err)
	}
	f.Setup = make(map[worktree.ID]runs.Probe, len(ids))
	for _, id := range ids {
		var p runs.Probe
		if r, ok := latest[id]; ok {
			p.Latest = &r
		}
		if r, ok := succeeded[id]; ok {
			p.LastSuccess = &r
		}
		f.Setup[id] = p
	}

	panes, err := status.Reporting(q)
	if err != nil {
		return fmt.Errorf("reading panes: %w", err)
	}
	f.Panes = map[task.ID][]*status.Pane{}
	var agents []agent.ID
	for _, p := range panes {
		id := task.ID(p.SessionID)
		f.Panes[id] = append(f.Panes[id], p)
		if p.AgentID != "" {
			agents = append(agents, p.AgentID)
		}
	}
	if f.Conversations, err = conversation.Latest(q, agents); err != nil {
		return fmt.Errorf("reading conversations: %w", err)
	}

	unfinished, err := run.Unfinished(q)
	if err != nil {
		return fmt.Errorf("reading workflow runs: %w", err)
	}
	f.Runs = make(map[task.ID]run.Run, len(unfinished))
	for id, r := range unfinished {
		f.Runs[task.ID(id)] = r
	}
	return nil
}

// owners asks once for each distinct owner of runs whether it still runs,
// and gives the answer by run. An owner ps can't check counts as running,
// as the engine counts it. A run with no owner asks nothing, and with no
// runs nothing is asked.
func (c *Composer) owners(runs map[task.ID]run.Run) map[run.ID]bool {
	out := map[run.ID]bool{}
	asked := map[run.Owner]bool{}
	for _, r := range runs {
		if r.Owner == (run.Owner{}) {
			continue
		}
		live, ok := asked[r.Owner]
		if !ok {
			alive, err := c.alive(r.Owner.PID, r.Owner.Started)
			live = err != nil || alive
			asked[r.Owner] = live
		}
		out[r.ID] = live
	}
	return out
}

// readFiles reads, for each worktree of a task, what its folder says, and
// fills in its setup's lock and hashes. Last commits are read only for
// tasks whose session isn't running.
func (c *Composer) readFiles(f *Facts) {
	now, tasksDir := c.now(), c.tasksDir()
	seen := map[worktree.ID]bool{}
	var stopped []worktree.Worktree
	for id, t := range f.Tasks {
		_, live := f.Running[sessionName(*f, t)]
		for _, wid := range f.Members[id] {
			w, ok := f.Worktrees[wid]
			if !ok {
				continue
			}
			seen[wid] = true
			f.OnDisk[wid] = worktree.IsWorktree(w.Path)
			f.OldLayout[wid] = task.InOldLayout(tasksDir, w.Path)
			f.Branches[wid] = worktree.Branch(w.Path)
			f.Setup[wid] = c.probe(f.Setup[wid], w, now)
			if !live {
				stopped = append(stopped, w)
			}
		}
	}
	c.readCommits(f, stopped, now)
	c.prune(seen, now)
}

// readCommits fills in the last commit of each worktree in ws: from the
// cache when git was asked in the last 5 minutes, else from git, at most 8
// at a time.
func (c *Composer) readCommits(f *Facts, ws []worktree.Worktree, now time.Time) {
	var ask []string
	asking := map[string]bool{}
	for _, w := range ws {
		r, ok := c.commits[w.Path]
		if (ok && now.Sub(r.read) < commitsFor) || asking[w.Path] {
			continue
		}
		asking[w.Path] = true
		ask = append(ask, w.Path)
	}

	got := make([]time.Time, len(ask))
	slots := make(chan struct{}, gitAtOnce)
	var wg sync.WaitGroup
	for i, path := range ask {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			got[i] = c.lastCommit(path)
		})
	}
	wg.Wait()

	for i, path := range ask {
		c.commits[path] = commitRead{at: got[i], read: now}
	}
	for _, w := range ws {
		f.LastCommit[w.ID] = c.commits[w.Path].at
	}
}

// probe fills in what runs' rules read from the files, only where they
// read it (runs.Probe): the setup lock while the latest run is
// unfinished, and the lockfiles' hashes once a run succeeded.
func (c *Composer) probe(p runs.Probe, w worktree.Worktree, now time.Time) runs.Probe {
	if p.Latest != nil && !p.Latest.Finished() {
		p.Locked = c.lock(w.ID, p.Latest.ID, now)
	}
	if p.LastSuccess != nil {
		p.Hashes = c.lockfileHashes(w, now)
	}
	return p
}

// lock is whether a process holds the worktree's setup lock, read again
// after 3 seconds or once a newer run started.
func (c *Composer) lock(id worktree.ID, run runs.ID, now time.Time) bool {
	if r, ok := c.locks[id]; ok && r.run == run && now.Sub(r.read) < setupFor {
		return r.locked
	}
	locked := c.locked(id)
	c.locks[id] = lockRead{run: run, locked: locked, read: now}
	return locked
}

// lockfileHashes is the hashes of the worktree's lockfiles. After 3
// seconds it looks at the lockfiles again, and hashes them only when one's
// size or modified time changed: hashing a large lockfile costs.
func (c *Composer) lockfileHashes(w worktree.Worktree, now time.Time) map[string]string {
	r, ok := c.hashes[w.ID]
	ok = ok && r.dir == w.Path
	if ok && now.Sub(r.read) < setupFor {
		return maps.Clone(r.hashes)
	}
	files := lockfileStats(w.Path)
	if !ok || !slices.Equal(files, r.files) {
		r.hashes = c.hashLockfiles(w.Path)
	}
	r.dir, r.files, r.read = w.Path, files, now
	c.hashes[w.ID] = r
	return maps.Clone(r.hashes)
}

// lockfileStats is the size and modified time of each of runs.Lockfiles
// in dir, in that order.
func lockfileStats(dir string) []fileStat {
	stats := make([]fileStat, len(runs.Lockfiles))
	for i, name := range runs.Lockfiles {
		if fi, err := os.Stat(filepath.Join(dir, name)); err == nil {
			stats[i] = fileStat{present: true, size: fi.Size(), mod: fi.ModTime().UnixNano()}
		}
	}
	return stats
}

// prune forgets what a later Gather would read again anyway: commit times
// past their 5 minutes, and the setup reads of worktrees this Gather
// didn't look at, such as removed ones.
func (c *Composer) prune(seen map[worktree.ID]bool, now time.Time) {
	maps.DeleteFunc(c.commits, func(_ string, r commitRead) bool { return now.Sub(r.read) >= commitsFor })
	maps.DeleteFunc(c.locks, func(id worktree.ID, _ lockRead) bool { return !seen[id] })
	maps.DeleteFunc(c.hashes, func(id worktree.ID, _ hashRead) bool { return !seen[id] })
}
