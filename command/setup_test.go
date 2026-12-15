package command

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"wisp/lib/client"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/add/addtest"
	"wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-setup/ports"
	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

// A failing database's error says whose number was being read.
func TestTaskNumberSaysWhoseNumberItReads(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	_, err = resume.Number(st, task.ID("qid::task:00000000-0000-7000-8000-000000000001"), "feat")
	if err == nil || !strings.HasPrefix(err.Error(), "reading feat's port number: ") || errs.CodeOf(err) != errs.Internal {
		t.Errorf("taskNumber on a closed database = %v, want an internal error starting reading feat's port number: ", err)
	}
}

// The setup run resume.BeginSetup begins gives the task its number, the
// one ports keeps, and resume.SetupEnv passes it on as WISP_NUMBER.
func TestSetupStillGetsItsNumber(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dir := filepath.Join(t.TempDir(), "backend", "feat")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	w := &task.Worktree{Name: "feat", Repo: "github.com/acme/backend", RepoName: "backend", Path: dir}
	if err := addtest.Record(st, w, filepath.Dir(dir), actor.Actor{Kind: actor.User}, ""); err != nil {
		t.Fatal(err)
	}
	if n, err := ports.Number(st.DB, w.TaskID.Qid()); err != nil || n != 0 {
		t.Fatalf("number %d, %v before setup, want none", n, err)
	}
	id, err := resume.BeginSetup(st, w, func(what string, err error) {
		if err != nil {
			t.Errorf("%s: %v", what, err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	n, err := resume.Number(st, w.TaskID, w.SessionName())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("the task's number after its first setup run = %d, want 1", n)
	}
	if env := resume.SetupEnv("", w, n); env.Number != n {
		t.Errorf("SetupEnv's number = %d, want %d", env.Number, n)
	}
	// The log lands at logs/setup-<repo>--<name>-<time>-<id>.log.
	r, err := setupruns.Latest(st, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.ID != id {
		t.Fatalf("latest run %v, want the one just begun (%v)", r.ID, id)
	}
	if dir := filepath.Dir(r.LogPath); dir != filepath.Join(filepath.Dir(st.Path), "logs") {
		t.Errorf("log in %s, want the logs folder beside the database", dir)
	}
	logName := regexp.MustCompile(`^setup-backend--feat-\d{8}-\d{6}-[a-z2-7]{8}\.log$`)
	if base := filepath.Base(r.LogPath); !logName.MatchString(base) {
		t.Errorf("log name %q doesn't match %s", base, logName)
	}
}

func TestTmuxInitReplacesAPickerSessionNotRunningWispPick(t *testing.T) {
	t.Setenv("WISP_TMUX_SOCKET", "ws-test-pickinit")
	if err := exec.Command("tmux", "-L", "ws-test-pickinit", "-f", "/dev/null", "new-session", "-d", "-s", "_wisp", "sleep 60").Run(); err != nil {
		t.Fatal(err)
	}
	tidyServer(t, "ws-test-pickinit")
	replaceForeignPicker()
	if exec.Command("tmux", "-L", "ws-test-pickinit", "has-session", "-t", "=_wisp").Run() == nil {
		t.Error("a _wisp session running something else is still there")
	}
}

// tidyServer, once the private server labelled sock is running, reads its
// socket's path. When the test ends it kills the server, then removes the
// socket file, which tmux leaves behind.
func tidyServer(t *testing.T, sock string) {
	t.Helper()
	out, err := exec.Command("tmux", "-L", sock, "display-message", "-p", "#{socket_path}").Output()
	t.Cleanup(func() {
		_ = exec.Command("tmux", "-L", sock, "kill-server").Run() // the server may be gone already
		if err == nil {
			_ = os.Remove(strings.TrimSpace(string(out)))
		}
	})
	if err != nil {
		t.Fatalf("reading the socket path of %s: %v", sock, err)
	}
}

// ws's picker, from before the rename, goes: prefix + s opens _wisp now.
func TestTmuxInitRemovesTheOldWsPicker(t *testing.T) {
	t.Setenv("WISP_TMUX_SOCKET", "ws-test-oldpicker")
	if err := exec.Command("tmux", "-L", "ws-test-oldpicker", "-f", "/dev/null", "new-session", "-d", "-s", "keep", "sleep 60").Run(); err != nil {
		t.Fatal(err)
	}
	tidyServer(t, "ws-test-oldpicker")
	if err := exec.Command("tmux", "-L", "ws-test-oldpicker", "-f", "/dev/null", "new-session", "-d", "-s", "_ws", "sleep 60 # ws pick --serve").Run(); err != nil {
		t.Fatal(err)
	}
	removeOldPicker()
	if exec.Command("tmux", "-L", "ws-test-oldpicker", "has-session", "-t", "=_ws").Run() == nil {
		t.Error("the old _ws picker is still there")
	}
	if exec.Command("tmux", "-L", "ws-test-oldpicker", "has-session", "-t", "=keep").Run() != nil {
		t.Error("removed another session")
	}
}

// A wait whose wisp was replaced since it started (an upgrade) runs the
// new build in its place, rather than wait on a wispd it can't talk to.
func TestSetupWaitRunsTheNewBuildOnceReplaced(t *testing.T) {
	realReconnect, realExec := reconnect, execSelf
	t.Cleanup(func() { reconnect, execSelf = realReconnect, realExec })
	reconnect = func(context.Context) (*client.Client, error) {
		return nil, errs.New(errs.Internal, "%w", &client.StaleError{Skew: &client.SkewError{}, Replaced: true})
	}
	ran := errors.New("ran the new build")
	execSelf = func() error { return ran }
	if err := waitForSetup("feat/backend"); !errors.Is(err, ran) {
		t.Errorf("waitForSetup once replaced = %v, want the new build run", err)
	}
}
