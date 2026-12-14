package api_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/wire"
)

// GET /v1/explain/{ref} is wisp explain: a pane's status and its recent
// status events, each described as wisp explain says it, for the pane a
// tmux pane id, a display id or a qid names, or for each pane of the task
// a name names. It only reads.
func TestExplainReadsAPanesStatusAndEvents(t *testing.T) {
	d := fixture(t, waiting(t))
	pid := qidtest.ID[qid.Pane](1)
	want := wire.ExplainPane{ID: pid.DisplayID(), TmuxPane: "%3", Window: "@1", Agent: "omp",
		Status: "needs you", Since: now.Add(-2 * time.Minute)}
	for _, ref := range []string{"%3", pid.DisplayID(), string(pid), "feat-x"} {
		got, err := d.client(d.home, "", "").Explain(context.Background(), 5*time.Second, ref)
		if err != nil {
			t.Fatalf("explain %s: %v", ref, err)
		}
		if len(got.Panes) != 1 {
			t.Fatalf("explain %s: %d panes, want 1: %+v", ref, len(got.Panes), got)
		}
		p := got.Panes[0]
		events := p.Events
		p.Events = nil
		if p.ID != want.ID || p.TmuxPane != want.TmuxPane || p.Window != want.Window || p.Agent != want.Agent ||
			p.Status != want.Status || !p.Since.Equal(want.Since) {
			t.Errorf("explain %s: pane %+v, want %+v", ref, p, want)
		}
		if len(events) != 1 || events[0].From != "no status" || events[0].To != "needs you" || events[0].Source != "hook" ||
			!events[0].At.Equal(now.Add(-2*time.Minute)) {
			t.Errorf("explain %s: events %+v, want the one from no status to needs you, by hook", ref, events)
		}
	}
}

// A name that is no task, and no pane, is not found, as wisp explain says;
// no name at all is a usage error, which wisp explain never sends.
func TestExplainOfNoSuchTaskIsNotFound(t *testing.T) {
	d := fixture(t)
	if code, body := d.status(t, wire.PathExplain); code != http.StatusBadRequest {
		t.Errorf("GET %s = %d %s, want 400", wire.PathExplain, code, body)
	}
	_, err := d.client(d.home, "", "").Explain(context.Background(), 5*time.Second, "nosuch")
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != wire.CodeNotFound || we.Message != "no task called nosuch" {
		t.Errorf("explain nosuch = %v, want not_found: no task called nosuch", err)
	}
}

// A task with no recorded panes has nothing to explain.
func TestExplainATaskWithNoPanesIsNotFound(t *testing.T) {
	d := fixture(t)
	_, err := d.client(d.home, "", "").Explain(context.Background(), 5*time.Second, "feat-x")
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != wire.CodeNotFound || we.Message != "no panes recorded for feat-x" {
		t.Errorf("explain feat-x = %v, want not_found: no panes recorded for feat-x", err)
	}
}
