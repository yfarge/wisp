package chores

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/apps/wispd/internal/compose"
)

// reloadFixture is a config.toml and the reload chore over it, scheduled
// on fake timers, with the config wispd read as it started.
type reloadFixture struct {
	t    *testing.T
	path string
	home string
	f    *fakeTimers
	l    *logged
	live *compose.Shared
	r    *Reload
	made int
	ran  *runs
}

func newReloadFixture(t *testing.T) *reloadFixture {
	t.Helper()
	home := t.TempDir()
	x := &reloadFixture{t: t, home: home, path: filepath.Join(home, ".config", "wisp", "config.toml"),
		f: newFakeTimers(t0), l: &logged{}, ran: newRuns()}
	x.write("tasks_dir = \"~/one\"\n")
	seen := ConfigStamp(x.path)
	cfg, err := compose.LoadConfig(x.path, home, x.l.logf)
	if err != nil {
		t.Fatal(err)
	}
	x.live = compose.NewShared(cfg)
	x.r = &Reload{Path: x.path, Seen: seen, Shared: x.live, Logf: x.l.logf,
		Read: func() (compose.Config, []string, error) { return compose.ReadConfig(x.path, home) }}
	c := x.r.Chore()
	if c.Name != "config" || c.Every != ConfigEvery || c.AtStart {
		t.Errorf("the reload chore = %q every %v, at start %v; want config, every 2 s, not at start", c.Name, c.Every, c.AtStart)
	}
	run := c.Run
	c.Run = func(ctx context.Context) error { err := run(ctx); _ = x.ran.run(ctx); return err }
	scheduled(t, x.f, x.l, c)
	return x
}

func (x *reloadFixture) write(content string) {
	x.t.Helper()
	if err := os.MkdirAll(filepath.Dir(x.path), 0o700); err != nil {
		x.t.Fatal(err)
	}
	if err := os.WriteFile(x.path, []byte(content), 0o600); err != nil {
		x.t.Fatal(err)
	}
}

// replace writes content to a new file and renames it over config.toml,
// as an editor saving atomically does: a new inode.
func (x *reloadFixture) replace(content string) {
	x.t.Helper()
	tmp := x.path + ".new"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		x.t.Fatal(err)
	}
	if err := os.Rename(tmp, x.path); err != nil {
		x.t.Fatal(err)
	}
}

// pass moves the clock to the chore's next check and waits for it.
func (x *reloadFixture) pass() {
	x.t.Helper()
	x.made++
	x.f.waitMade(x.t, x.made)
	x.f.advance(ConfigEvery)
	x.ran.wait(x.t, "every 2 s")
}

func (x *reloadFixture) tasksDir() string { return x.live.Get().Task.TasksDir }

// wispd checks config.toml every 2 s, and reads it again when its mtime or
// inode changed: what it reads is the config its chores, its reads and
// its composer use (F12). Commands load it per request anyway.
func TestAGoodConfigIsPickedUp(t *testing.T) {
	if ConfigEvery != 2*time.Second {
		t.Errorf("ConfigEvery = %v, want 2s", ConfigEvery)
	}
	x := newReloadFixture(t)
	if got := x.tasksDir(); got != filepath.Join(x.home, "one") {
		t.Fatalf("tasks_dir at the start = %q", got)
	}
	x.pass()
	if got := x.l.all(); len(got) != 0 {
		t.Errorf("an unchanged file logged %q", got)
	}
	x.write("tasks_dir = \"~/two\"\n")
	future := time.Now().Add(time.Minute)
	if err := os.Chtimes(x.path, future, future); err != nil {
		t.Fatal(err)
	}
	x.pass()
	if got := x.tasksDir(); got != filepath.Join(x.home, "two") {
		t.Errorf("after an edit, tasks_dir = %q, want ~/two", got)
	}
	x.replace("tasks_dir = \"~/three\"\nunknown_key = 1\n")
	x.pass()
	if got := x.tasksDir(); got != filepath.Join(x.home, "three") {
		t.Errorf("after a new file was renamed over it, tasks_dir = %q, want ~/three", got)
	}
	if x.r.Error() != "" {
		t.Errorf("Error() = %q, want none", x.r.Error())
	}
	logs := strings.Join(x.l.all(), "\n")
	if strings.Count(logs, "config: reloaded "+x.path) != 2 || !strings.Contains(logs, `unknown config key "unknown_key"`) {
		t.Errorf("logged %q, want each reload, with its warnings", logs)
	}
}

// A config.toml that no longer decodes leaves the config in force as it
// was: the error is logged once, and kept for wisp doctor (Error) until
// the file decodes again.
func TestABadConfigKeepsTheOldOne(t *testing.T) {
	x := newReloadFixture(t)
	x.replace("tasks_dir = [\n")
	for range 3 {
		x.pass()
	}
	if got := x.tasksDir(); got != filepath.Join(x.home, "one") {
		t.Errorf("tasks_dir = %q, want the old ~/one kept", got)
	}
	if e := x.r.Error(); e == "" {
		t.Error("Error() is empty while the file doesn't decode")
	}
	if got := x.l.all(); len(got) != 1 || !strings.HasPrefix(got[0], "config: ") || !strings.Contains(got[0], "keeps the previous config") {
		t.Errorf("logged %q, want the error once", got)
	}
	x.replace("tasks_dir = \"~/fixed\"\n")
	x.pass()
	if got := x.tasksDir(); got != filepath.Join(x.home, "fixed") {
		t.Errorf("once fixed, tasks_dir = %q, want ~/fixed", got)
	}
	if e := x.r.Error(); e != "" {
		t.Errorf("once fixed, Error() = %q, want none", e)
	}
}

// Each read of a changed config.toml calls Changed once, whether it
// decodes or not, after Error says what it read: wispd's task watch
// reads the config's error then. A check that finds the file unchanged
// calls nothing.
func TestAConfigReadPokes(t *testing.T) {
	x := newReloadFixture(t)
	var seen []string // Error() as each call of Changed found it
	x.r.Changed = func() { seen = append(seen, x.r.Error()) }
	x.pass()
	if len(seen) != 0 {
		t.Fatalf("an unchanged file called Changed %d times", len(seen))
	}
	x.replace("tasks_dir = [\n")
	x.pass()
	if len(seen) != 1 || seen[0] == "" {
		t.Fatalf("a file that doesn't decode: Changed saw %q, want its error once", seen)
	}
	x.pass()
	if len(seen) != 1 {
		t.Fatalf("the same bad file, unchanged: Changed called %d times in all, want 1", len(seen))
	}
	x.replace("tasks_dir = \"~/fixed\"\n")
	x.pass()
	if len(seen) != 2 || seen[1] != "" {
		t.Errorf("a file that decodes: Changed saw %q, want no error the second time", seen)
	}
}
