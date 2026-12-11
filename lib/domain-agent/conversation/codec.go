package conversation

import (
	"database/sql"

	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/conversation/internal/db"
	"wisp/lib/gateway/sqlite"
)

// recapAt is a recap's time as the nullable recap_at column: NULL for the
// zero time.
func recapAt(a agent.Info) sql.NullString {
	return sqlite.NullTime(a.RecapAt)
}

// saveParams is what save stores of a conversation: an empty field is NULL,
// which keeps the old value.
func saveParams(agentID agent.ID, sessionID string, a agent.Info) db.SaveConversationParams {
	return db.SaveConversationParams{
		TranscriptPath: sqlite.NullText(a.TranscriptPath), Name: sqlite.NullText(a.Title),
		Recap: sqlite.NullText(a.Recap), RecapAt: recapAt(a),
		LastPrompt: sqlite.NullText(a.LastPrompt), LastReply: sqlite.NullText(a.LastReply),
		AgentID: string(agentID), SessionID: sessionID,
	}
}

// transcriptParams is what SaveTranscript stores: the transcript path and
// name keep their old values when empty, and the recap and exchange are
// replaced, an empty one becoming NULL.
func transcriptParams(agentID agent.ID, sessionID string, a agent.Info) db.SaveTranscriptOfParams {
	return db.SaveTranscriptOfParams{
		TranscriptPath: sqlite.NullText(a.TranscriptPath), Name: sqlite.NullText(a.Title),
		Recap: sqlite.NullText(a.Recap), RecapAt: recapAt(a),
		LastPrompt: sqlite.NullText(a.LastPrompt), LastReply: sqlite.NullText(a.LastReply),
		AgentID: string(agentID), SessionID: sessionID,
	}
}

// titlesFromRow reads a conversation's titles. A NULL pending name, name or
// checked goal reads as "".
func titlesFromRow(r db.TitlesOfRow) Titles {
	return Titles{
		Pending: sqlite.Text(r.NamePending), Shown: sqlite.Text(r.Name),
		Checked: r.Checked, CheckedGoal: sqlite.Text(r.NameCheckedGoal),
	}
}

// infoFromLatestRow reads an agent's newest conversation. A NULL column
// reads as "", and a NULL recap_at as the zero time, as agent.Get reads one.
func infoFromLatestRow(r db.LatestConversationsRow) agent.Info {
	return agent.Info{
		SessionID: r.SessionID, TranscriptPath: sqlite.Text(r.TranscriptPath), Title: sqlite.Text(r.Name),
		Recap: sqlite.Text(r.Recap), RecapAt: sqlite.Time(r.RecapAt),
		LastPrompt: sqlite.Text(r.LastPrompt), LastReply: sqlite.Text(r.LastReply),
	}
}
