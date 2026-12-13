package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/apps/wispd/internal/caller"
	"wisp/lib/domain-repo/permissions"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-task/task/tasktest"
	"wisp/lib/wire"
)

// withRouterTask adds task ENG-1, in a folder of its own, with backend
// and frontend worktrees whose settings are as given ("" for none), and
// gives the task's folder.
func (f *edgeFixture) withRouterTask(t *testing.T, backend, frontend string) string {
	t.Helper()
	folder := filepath.Join(t.TempDir(), "ENG-1")
	for repo, settings := range map[string]string{"backend": backend, "frontend": frontend} {
		dir := filepath.Join(folder, repo)
		if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil {
			t.Fatal(err)
		}
		if settings != "" {
			if err := os.WriteFile(filepath.Join(dir, ".claude", "settings.json"), []byte(settings), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		tasktest.MustAdd(t, f.d.Store, &task.Worktree{Name: "ENG-1", Repo: "github.com/acme/" + repo, RepoName: repo, Path: dir,
			CreatedAt: time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)}, folder)
	}
	return folder
}

// postRouter posts call to POST /v1/router, through the edge, from an
// agent's hook that sent no token.
func (f *edgeFixture) postRouter(call any) *httptest.ResponseRecorder {
	return f.serve(http.HandlerFunc(f.d.router), caller.Evidence{Peer: caller.Peer{PID: 102}, TmuxSocket: tmuxSocket, TmuxPane: "%1"},
		http.MethodPost, wire.PathRouter, call)
}

func routerAnswer(t *testing.T, rec *httptest.ResponseRecorder) wire.RouterAnswer {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST %s: %d %s", wire.PathRouter, rec.Code, rec.Body)
	}
	var a wire.RouterAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		t.Fatalf("answer %s: %v", rec.Body, err)
	}
	return a
}

func routerInput(tool, cwd string, input map[string]any) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"tool_name": tool, "cwd": cwd, "tool_input": input})
	return b
}

// wispd answers the router with the call's task and, for each repo the
// call is about, what permissions.Route decided: its matching hooks, its
// settings' error, and its rules' decision. It never decides who is
// calling: the router can't wait for ps and tmux. It logs nothing of the
// call.
func TestTheRouterRouteAnswersWithEachTargetReposDecision(t *testing.T) {
	f := newEdgeFixture(t)
	folder := f.withRouterTask(t,
		`{"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "guard.sh", "timeout": 5}]}]},
		  "permissions": {"deny": ["Bash(rm *)"]}}`,
		`{"hooks": {`)
	in := routerInput("Bash", folder, map[string]any{"command": "rm -rf backend/the-secret frontend/x"})
	a := routerAnswer(t, f.postRouter(wire.RouterCall{Event: "PreToolUse", Cwd: folder, Input: in}))

	repos := []permissions.RepoDir{{Name: "backend", Dir: filepath.Join(folder, "backend")}, {Name: "frontend", Dir: filepath.Join(folder, "frontend")}}
	var want []wire.RouterRepo
	for _, r := range permissions.Route("PreToolUse", in, repos, permissions.ReadSettings) {
		w := wire.RouterRepo{Name: r.Name, Dir: r.Dir, Hooks: r.Hooks, Error: r.Error}
		if r.Decision != "" {
			w.Rule = &wire.RouterRule{Decision: r.Decision, Rule: r.Rule}
		}
		want = append(want, w)
	}
	got, _ := json.Marshal(a.Repos)
	wantJSON, _ := json.Marshal(want)
	if a.Task != "ENG-1" || string(got) != string(wantJSON) {
		t.Errorf("answer = %s in %s, want ENG-1 with %s", got, a.Task, wantJSON)
	}
	// What that is, in full: backend's hook and its deny; frontend's error.
	if len(a.Repos) != 2 || a.Repos[0].Rule == nil || a.Repos[0].Rule.Decision != "deny" || !strings.Contains(string(a.Repos[0].Hooks), "guard.sh") ||
		a.Repos[1].Error == "" || a.Repos[1].Rule != nil {
		t.Errorf("answer = %+v, want backend's hook and deny, and frontend's error", a)
	}
	if *f.reads != 0 {
		t.Errorf("the router route read ps or tmux's panes %d times, want none", *f.reads)
	}
	if strings.Contains(f.logs.String(), "the-secret") {
		t.Errorf("wispd's log holds the call:\n%s", f.logs)
	}
}

// A call outside any task, or about no repo, is answered with none.
func TestTheRouterRouteAnswersNoRepoOutsideATask(t *testing.T) {
	f := newEdgeFixture(t)
	folder := f.withRouterTask(t, "", "")
	for _, c := range []wire.RouterCall{
		{Event: "PreToolUse", Cwd: t.TempDir(), Input: routerInput("Bash", "/elsewhere", map[string]any{"command": "make"})},
		{Event: "PreToolUse", Cwd: folder, Input: routerInput("Bash", folder, map[string]any{"command": "ls"})},
		{Event: "UserPromptSubmit", Cwd: folder, Input: routerInput("Bash", filepath.Join(folder, "backend"), map[string]any{"command": "make"})},
	} {
		if a := routerAnswer(t, f.postRouter(c)); len(a.Repos) != 0 {
			t.Errorf("%+v: answer = %+v, want no repo", c, a)
		}
	}
}

// A body that isn't a router call is refused: 400.
func TestTheRouterRouteRefusesABodyThatIsntACall(t *testing.T) {
	f := newEdgeFixture(t)
	if rec := f.postRouter("not a call"); rec.Code != http.StatusBadRequest {
		t.Errorf("POST %s with a string: %d %s, want 400", wire.PathRouter, rec.Code, rec.Body)
	}
	if rec := f.postRouter(wire.RouterCall{Event: "PreToolUse", Cwd: "/x", Input: json.RawMessage(`[1]`)}); rec.Code != http.StatusBadRequest {
		t.Errorf("POST %s with input that isn't an object: %d %s, want 400", wire.PathRouter, rec.Code, rec.Body)
	}
}
