package migrate

import (
	"context"
	"io"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	repoconfig "wisp/lib/domain-repo/config"
	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/scripts"
)

// Decision 8: when migrate can't build a task's session again because its
// setup run can't be recorded, that is the error of its rebuild step,
// which parks the run, and wisp migrate reports it as that task's failure.
func TestResumeSessionFailsOnASetupRunThatCantBegin(t *testing.T) {
	r := newRig(t)
	m := r.lone("mobile", "feat")
	ws, err := task.Members(r.st, m.id)
	if err != nil || len(ws) != 1 {
		t.Fatalf("members = %v, %v", ws, err)
	}
	w := ws[0]
	// Its last setup run failed, so the rebuild runs setup again.
	id, err := setupruns.Begin(r.st, &setupruns.Target{ID: w.ID, TaskID: w.TaskID.Qid(), Label: w.Qualified(), Path: w.Path})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := setupruns.Execute(context.Background(), r.st, id, []string{"exit 1"}, scripts.Env{WorktreePath: w.Path}, io.Discard); err != nil {
		t.Fatal(err)
	}
	// A setup run can't be recorded, as a database that can't be written.
	if _, err := r.st.DB.Exec(`CREATE TRIGGER no_runs BEFORE INSERT ON setup_run BEGIN SELECT RAISE(ABORT, 'no setup runs'); END`); err != nil {
		t.Fatal(err)
	}
	// No tmux: should a session be built after all, it fails at once.
	t.Setenv("PATH", t.TempDir())
	d := r.deps()
	d.Config.Repo = repoconfig.Section{Setup: []string{"true"}}

	err = d.steps().ResumeSession(actor.With(context.Background(), asUser), m.id)
	if err == nil || !strings.Contains(err.Error(), "no setup runs") {
		t.Errorf("ResumeSession: %v, want …no setup runs…", err)
	}
}
