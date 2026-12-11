package command

import (
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-task/task"
)

// wisp rename moves the snapshot's pane folders and each agent's resume
// folder with the task's folder.
func TestRenameMovesSnapshotAndResumeDirsInOneTransaction(t *testing.T) {
	s := taskSandbox(t, "")
	if out, err := s.wisp(s.home, "snapshot"); err != nil {
		t.Fatalf("wisp snapshot: %v\n%s", err, out)
	}
	if out, err := s.wisp(s.home, "archive", "ENG-1"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}
	old, folder := s.path("worktrees/ENG-1"), s.path("worktrees/ENG-2")
	st := s.store()
	tk, err := task.FindTask(st, "ENG-1")
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	s.sql(`INSERT INTO pane (id, display_id, session_id, created_at) VALUES (?, ?, ?, '2026-12-01T09:00:00.000000000Z')`, fakePane(9), displayOf(fakePane(9)), tk.ID)
	s.sql(`INSERT INTO agent (id, display_id, task_id, pane_id, harness, resume_command, resume_cwd, started_at)
		VALUES (?, ?, ?, ?, 'claude', '["claude"]', ?, '2026-12-01T09:00:00.000000000Z')`, fakeAgent(9), displayOf(fakeAgent(9)), tk.ID, fakePane(9), filepath.Join(old, "backend"))

	if out, err := s.wisp(s.home, "rename", "ENG-1", "ENG-2"); err != nil {
		t.Fatalf("wisp rename: %v\n%s", err, out)
	}

	st = s.store()
	defer st.Close()
	snap, err := snapshot.Get(st, tk.ID.Qid())
	if err != nil || snap == nil {
		t.Fatalf("the snapshot: %+v, %v", snap, err)
	}
	moved := 0
	for _, w := range snap.Windows {
		for _, p := range w.Panes {
			if p.Dir == old || strings.HasPrefix(p.Dir, old+"/") {
				t.Errorf("window %s's pane is still in %s", w.Name, p.Dir)
			}
			if strings.HasPrefix(p.Dir, folder+"/") {
				moved++
			}
		}
	}
	if moved == 0 {
		t.Errorf("no pane folder moved under %s: %+v", folder, snap.Windows)
	}
	r, err := agent.GetResume(st, pane.ID(fakePane(9)))
	if err != nil || r.Cwd != filepath.Join(folder, "backend") {
		t.Errorf("the agent's resume folder = %q (%v), want %s", r.Cwd, err, filepath.Join(folder, "backend"))
	}
}
