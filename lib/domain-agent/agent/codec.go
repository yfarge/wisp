package agent

import (
	"database/sql"
	"encoding/json"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent/internal/db"
	"wisp/lib/domain-session/pane"
	"wisp/lib/gateway/sqlite"
)

// nullPane is a pane id as the nullable pane_id column. An empty id is
// still a filter, which no agent matches.
func nullPane(paneID pane.ID) sql.NullString {
	return sql.NullString{String: string(paneID), Valid: true}
}

// insertParams is a new agent's row: its qid, that qid's display id, its
// task and pane, and when it started.
func insertParams(id ID, taskID qid.Qid, paneID pane.ID, harness string, startedAt time.Time) db.InsertAgentParams {
	return db.InsertAgentParams{
		ID: string(id), DisplayID: id.DisplayID(), TaskID: string(taskID), PaneID: nullPane(paneID),
		Harness: harness, StartedAt: sqlite.Stamp(startedAt),
	}
}

// resumeParams is an agent's resume record as SetResume writes it: the
// command as JSON, an empty cwd or owner start as NULL, and any earlier
// restore attempt cleared.
func resumeParams(id ID, r Resume) (db.SetResumeParams, error) {
	cmd, err := json.Marshal(r.Command)
	if err != nil {
		return db.SetResumeParams{}, err
	}
	return db.SetResumeParams{
		ResumeCommand: sqlite.NullText(string(cmd)), ResumeCwd: sqlite.NullText(r.Cwd),
		OwnerPid:     sql.NullInt64{Int64: int64(r.OwnerPID), Valid: true},
		OwnerStarted: sqlite.NullText(r.OwnerStarted), ID: string(id),
	}, nil
}

// fromResumeRow reads a pane's resume record. A pane whose agent has no
// record reads with no command and zeros.
func fromResumeRow(r db.ResumeOfPaneRow) Resume {
	out := Resume{
		PaneID: pane.ID(r.ID), SessionID: qid.Qid(r.SessionID), TmuxPane: sqlite.Text(r.TmuxPane),
		Cwd: sqlite.Text(r.ResumeCwd), OwnerPID: int(r.OwnerPid.Int64), OwnerStarted: sqlite.Text(r.OwnerStarted),
		RestoreState: sqlite.Text(r.RestoreState),
	}
	if r.ResumeCommand.Valid {
		if err := json.Unmarshal([]byte(r.ResumeCommand.String), &out.Command); err != nil {
			out.Command = nil // an unreadable command is no command
		}
	}
	return out
}

// infoFromRow reads a conversation's row. A NULL column reads as "" and a
// NULL recap_at as the zero time.
func infoFromRow(r db.ConversationOfPaneRow) Info {
	return Info{
		SessionID: r.SessionID, TranscriptPath: sqlite.Text(r.TranscriptPath), Title: sqlite.Text(r.Name),
		Recap: sqlite.Text(r.Recap), RecapAt: sqlite.Time(r.RecapAt),
		LastPrompt: sqlite.Text(r.LastPrompt), LastReply: sqlite.Text(r.LastReply),
	}
}

// listedFromRow reads a listed pane. A NULL reason or conversation column
// reads as "", and a NULL recap_at as the zero time.
func listedFromRow(r db.ListedPanesRow) Listed {
	return Listed{
		ID: pane.ID(r.ID), SessionID: qid.Qid(r.SessionID), TmuxPane: sqlite.Text(r.TmuxPane),
		Window: sqlite.Text(r.Window), Agent: r.Harness, Status: r.Status, Reason: sqlite.Text(r.Reason),
		StatusSince: sqlite.Time(sqlite.NullText(r.Since)), Seen: r.Seen != 0,
		Info: Info{
			SessionID: sqlite.Text(r.ConversationSessionID), TranscriptPath: sqlite.Text(r.TranscriptPath),
			Title: sqlite.Text(r.Name), Recap: sqlite.Text(r.Recap), RecapAt: sqlite.Time(r.RecapAt),
			LastPrompt: sqlite.Text(r.LastPrompt), LastReply: sqlite.Text(r.LastReply),
		},
	}
}
