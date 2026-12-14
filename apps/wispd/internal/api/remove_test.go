package api_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/wire"
)

// removeAs posts in to POST /v1/tasks/remove from cwd, with env as the
// client's environment (its headers: AI_AGENT, a token), into started.
func (d daemon) removeAs(cwd string, env map[string]string, in wire.RemoveTask) (wire.Started, error) {
	c := client.New(d.paths.Socket, client.WithBuild(build), client.WithCwd(cwd),
		client.WithEnv(func(k string) string { return env[k] }))
	var got wire.Started
	if in.Env == nil {
		in.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + d.home}
	}
	err := post(c, wire.PathRemoveTask, in, &got)
	return got, err
}

// A remove of a task that doesn't exist is not found, as wisp remove says.
func TestARemoveOfNoTaskIsNotFound(t *testing.T) {
	d := fixture(t)
	_, err := d.removeAs(d.home, nil, wire.RemoveTask{TaskRef: wire.TaskRef{Ref: "nosuch"}})
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != string(errs.NotFound) {
		t.Errorf("remove nosuch = %v, want not found", err)
	}
}

// An agent's remove is checked as the agent: one of a task outside its
// scope is refused through the route, before anything changes.
func TestAnAgentsRemoveOutsideItsScopeIsRefused(t *testing.T) {
	d := fixture(t)
	_, err := d.removeAs(d.home, map[string]string{"AI_AGENT": "claude-code"}, wire.RemoveTask{TaskRef: wire.TaskRef{Ref: "feat-x"}})
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != string(errs.RefusedForAgent) || !strings.Contains(we.Message, "agents can't") {
		t.Errorf("an agent's remove of feat-x = %v, want refused", err)
	}
	if _, err := os.Stat(d.tasksDir + "/feat-x/backend"); err != nil {
		t.Errorf("feat-x's backend went: %v", err)
	}
}

// The config is read for each remove: one that won't load is today's
// error.
func TestARemoveReadsTheConfigItRuns(t *testing.T) {
	d := fixture(t)
	path := filepath.Join(d.home, ".config", "wisp", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("tasks_dir = [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := d.removeAs(d.home, nil, wire.RemoveTask{TaskRef: wire.TaskRef{Ref: "feat-x"}})
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != string(errs.Internal) || !strings.HasPrefix(we.Message, "failed to load config: ") {
		t.Errorf("remove with a broken config = %v, want failed to load config", err)
	}
}
