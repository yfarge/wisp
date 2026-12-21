package session

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/stdio"
	sessionconfig "wisp/lib/domain-session/config"
	"wisp/lib/gateway/tmux"
)

// isAgent is the default [restore] allow list's test: a command whose
// first word is claude or omp starts an agent.
func isAgent(cmd string) bool {
	f := strings.Fields(cmd)
	return len(f) > 0 && slices.Contains([]string{"claude", "omp"}, filepath.Base(f[0]))
}

// layoutTask is cache-tab with two repos, backend and frontend; hasSetup names
// the repos that have setup.
func layoutTask(hasSetup ...string) (Task, []Repo) {
	t := Task{Folder: "/wt/cache-tab", Exe: "/bin/ws"}
	var repos []Repo
	for _, name := range []string{"backend", "frontend"} {
		repos = append(repos, Repo{Name: name, Path: "/wt/cache-tab/" + name, Address: "cache-tab/" + name,
			HasSetup: slices.Contains(hasSetup, name)})
	}
	return t, repos
}

// The four add fixtures: Layout gives the windows wisp add gave before it
// moved here (taskWindows and repoWindows on main), in order, the agent
// windows' commands as config.toml has them. wisp agent claude -- goes in
// front of an agent window's command when it's opened (claude.StartCommand).
func TestLayoutMatchesTodaysWindows(t *testing.T) {
	cases := []struct {
		name     string
		windows  []sessionconfig.Window
		hasSetup []string
		want     []Window
	}{
		{
			name: "an agent window, and each repo's, one waiting for setup",
			windows: []sessionconfig.Window{
				{Name: "editor", Command: "nvim ."},
				{Name: "claude", Command: "claude --permission-mode=auto"},
				{Name: "server", Command: "pnpm dev", WaitForSetup: true},
			},
			hasSetup: []string{"backend"},
			want: []Window{
				{"claude", "/wt/cache-tab", "claude --permission-mode=auto", true},
				{"backend:editor", "/wt/cache-tab/backend", "nvim .", false},
				{"backend:server", "/wt/cache-tab/backend", "'/bin/ws' setup --wait --until-success 'cache-tab/backend' && pnpm dev", false},
				{"frontend:editor", "/wt/cache-tab/frontend", "nvim .", false},
				{"frontend:server", "/wt/cache-tab/frontend", "pnpm dev", false},
			},
		},
		{
			name:    "the sandbox's one shell",
			windows: []sessionconfig.Window{{Name: "terminal"}},
			want: []Window{
				{"backend:terminal", "/wt/cache-tab/backend", "", false},
				{"frontend:terminal", "/wt/cache-tab/frontend", "", false},
			},
		},
		{
			name:     "a shell that waits for setup stays a plain shell",
			windows:  []sessionconfig.Window{{Name: "server", Command: "pnpm dev", WaitForSetup: true}, {Name: "shell", WaitForSetup: true}},
			hasSetup: []string{"backend", "frontend"},
			want: []Window{
				{"backend:server", "/wt/cache-tab/backend", "'/bin/ws' setup --wait --until-success 'cache-tab/backend' && pnpm dev", false},
				{"backend:shell", "/wt/cache-tab/backend", "", false},
				{"frontend:server", "/wt/cache-tab/frontend", "'/bin/ws' setup --wait --until-success 'cache-tab/frontend' && pnpm dev", false},
				{"frontend:shell", "/wt/cache-tab/frontend", "", false},
			},
		},
		{
			name:    "the default windows",
			windows: sessionconfig.DefaultWindows(),
			want: []Window{
				{"claude", "/wt/cache-tab", "claude", true},
				{"backend:editor", "/wt/cache-tab/backend", "nvim .", false},
				{"backend:terminal", "/wt/cache-tab/backend", "", false},
				{"frontend:editor", "/wt/cache-tab/frontend", "nvim .", false},
				{"frontend:terminal", "/wt/cache-tab/frontend", "", false},
			},
		},
	}
	for _, c := range cases {
		task, repos := layoutTask(c.hasSetup...)
		got := Layout(task, repos, sessionconfig.Section{Windows: c.windows}, isAgent)
		if fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%s:\ngot  %v\nwant %v", c.name, got, c.want)
		}
		// One repo's windows, as a repo joining the task gets them.
		var want []Window
		for _, w := range c.want {
			if strings.HasPrefix(w.Name, "frontend:") {
				want = append(want, w)
			}
		}
		if got := RepoLayout(task, repos[1], sessionconfig.Section{Windows: c.windows}, isAgent); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s, frontend alone:\ngot  %v\nwant %v", c.name, got, want)
		}
	}
}

// waitFile waits for a window's command to write path, and gives what it
// wrote.
func waitFile(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			return strings.TrimSpace(string(b))
		}
		if time.Now().After(deadline) {
			t.Fatalf("no window's command wrote %s", path)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Open makes the session with its windows in order, tagged with the task
// and carrying its environment, and types each window's command.
func TestOpenMakesTheSessionWithItsWindowsAndTags(t *testing.T) {
	sandboxServer(t)
	t.Cleanup(func() { _ = tmux.KillServer() })
	dir := t.TempDir()
	mark := filepath.Join(dir, "ran")
	ws := []Window{{Name: "a", Dir: dir, Command: "echo $WISP_NUMBER > " + mark}, {Name: "backend:b", Dir: dir}}
	if err := Open(t.Context(), "feat", ws, Tags{Task: "qid::task:abcd", Env: map[string]string{"WISP_NUMBER": "3"}}); err != nil {
		t.Fatal(err)
	}
	if got, err := tmux.ListWindows("feat", "#{window_name}"); err != nil || got != "a\nbackend:b" {
		t.Errorf("windows = %q, %v; want a and backend:b", got, err)
	}
	if got := tmux.SessionOption("feat", Tag); got != "qid::task:abcd" {
		t.Errorf("%s = %q", Tag, got)
	}
	if got := waitFile(t, mark); got != "3" {
		t.Errorf("the first window saw WISP_NUMBER = %q, want the session's 3", got)
	}
	// Into a session running already, Open adds its windows.
	if err := Open(t.Context(), "feat", []Window{{Name: "frontend:c", Dir: dir}}, Tags{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := tmux.ListWindows("feat", "#{window_name}"); got != "a\nbackend:b\nfrontend:c" {
		t.Errorf("windows = %q, want frontend:c added", got)
	}
}

// A session wispd starts takes the run's environment, as one started from
// your shell would, less an agent's variables; never wispd's own. With no
// server running, the server starts with it too (F12).
func TestOpenStartsTheSessionWithTheRunsEnvironment(t *testing.T) {
	sandboxServer(t)
	t.Cleanup(func() { _ = tmux.KillServer() })
	t.Setenv("X_ONLY_WISPD", "1")
	dir := t.TempDir()
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "SHELL=/bin/sh", "X_FROM_SHELL=1", "WISP_AGENT=tok"}
	ctx := stdio.WithEnv(t.Context(), env)
	seen := filepath.Join(dir, "seen")
	cmd := `echo "shell=$X_FROM_SHELL wispd=$X_ONLY_WISPD agent=$WISP_AGENT" > ` + seen
	if err := Open(ctx, "feat", []Window{{Name: "a", Dir: dir, Command: cmd}}, Tags{}); err != nil {
		t.Fatal(err)
	}
	if got := waitFile(t, seen); got != "shell=1 wispd= agent=" {
		t.Errorf("the pane saw %q, want the run's variable alone", got)
	}
}

// An agent's hook reads @ws_session as soon as the agent starts, so the
// session has it before any window's command runs.
func TestOpenTagsTheSessionBeforeCommandsRun(t *testing.T) {
	sandboxServer(t)
	t.Cleanup(func() { _ = tmux.KillServer() })
	dir := t.TempDir()
	out := filepath.Join(dir, "seen")
	read := fmt.Sprintf("tmux -L %s show-options -v -t '=feat:' @ws_session > %s", os.Getenv("WISP_TMUX_SOCKET"), out)
	if err := Open(t.Context(), "feat", []Window{{Name: "a", Dir: dir, Command: read}}, Tags{Task: "qid::task:abcd"}); err != nil {
		t.Fatal(err)
	}
	if got := waitFile(t, out); got != "qid::task:abcd" {
		t.Errorf("the window's command saw @ws_session = %q", got)
	}
}

// With base-index 1 in tmux.conf there is no window 0; a session still
// gets its windows named, its commands run and its first window current.
func TestOpenWorksWithAnyBaseIndex(t *testing.T) {
	sandboxServer(t)
	t.Cleanup(func() { _ = tmux.KillServer() })
	newSession(t, "keep", "x") // a server to set the option on
	if err := tmux.SetGlobalOption("base-index", "1"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	mark := filepath.Join(dir, "ran")
	if err := Open(t.Context(), "feat", []Window{{Name: "a", Dir: dir, Command: "echo ran > " + mark}, {Name: "backend:b", Dir: dir}}, Tags{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := tmux.ListWindows("feat", "#{window_name} #{window_active}"); got != "a 1\nbackend:b 0" {
		t.Errorf("windows and which is current = %q, want a (current) and backend:b", got)
	}
	waitFile(t, mark)
}
