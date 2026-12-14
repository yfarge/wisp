package runs

import (
	"reflect"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-setup/runs/internal/db"
)

func TestCodecRunRoundTrips(t *testing.T) {
	f := newFixture(t)
	q := db.New(f.st.DB)
	started := time.Date(2026, 3, 12, 10, 0, 0, 123456789, time.UTC)
	finished := started.Add(time.Minute)
	pane := qidtest.ID[qid.Pane](7)
	code := 3

	every := Run{
		WorktreeID: f.ws.ID, StartedAt: started, FinishedAt: &finished, ExitCode: &code,
		LogPath: "/logs/a.log", PaneID: pane,
		LockfileHashes: map[string]string{"pnpm-lock.yaml": "abc", "uv.lock": "def"},
	}
	// Every nullable column NULL: no finish, no exit code, no hashes, no pane.
	none := Run{
		WorktreeID: f.ws.ID, StartedAt: started, LogPath: "/logs/b.log",
		LockfileHashes: map[string]string{},
	}

	for name, want := range map[string]Run{"every column set": every, "every nullable column NULL": none} {
		id := qid.NewOf[qid.SetupRun](want.StartedAt)
		if err := q.BeginRun(background, beginParams(id, want.WorktreeID, want.StartedAt, want.LogPath)); err != nil {
			t.Fatal(err)
		}
		if want.PaneID != "" {
			if err := q.SetRunPane(background, setPaneParams(id, want.PaneID)); err != nil {
				t.Fatal(err)
			}
		}
		if want.FinishedAt != nil {
			if err := q.FinishRun(background, finishParams(id, *want.FinishedAt, *want.ExitCode, want.LockfileHashes)); err != nil {
				t.Fatal(err)
			}
		}
		row, err := q.GetRun(background, string(id))
		if err != nil {
			t.Fatal(err)
		}
		want.ID = id
		if got := fromRow(row); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: round trip of %+v = %+v", name, want, got)
		}
	}
}
