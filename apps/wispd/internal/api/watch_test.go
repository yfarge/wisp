package api_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// watch reads GET /v1/runs/{ref}?watch to its end, an update a line, and
// gives its status and content type. It may run in a goroutine: it fails
// the test with Errorf.
func (d daemon) watch(t *testing.T, ref string) (int, string, []wire.RunUpdate) {
	t.Helper()
	c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var dl net.Dialer
		return dl.DialContext(ctx, "unix", d.paths.Socket)
	}}}
	req, err := http.NewRequest(http.MethodGet, "http://wispd"+wire.PathRun+ref+"?watch", nil)
	if err != nil {
		t.Error(err)
		return 0, "", nil
	}
	req.Header.Set(wire.HeaderBuild, build)
	req.Header.Set(wire.HeaderAPI, strconv.Itoa(wire.API))
	resp, err := c.Do(req)
	if err != nil {
		t.Error(err)
		return 0, "", nil
	}
	defer resp.Body.Close()
	var us []wire.RunUpdate
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		var u wire.RunUpdate
		if err := json.Unmarshal(sc.Bytes(), &u); err != nil {
			t.Errorf("a line that isn't an update: %q: %v", sc.Text(), err)
			continue
		}
		us = append(us, u)
	}
	if err := sc.Err(); err != nil {
		t.Error(err)
	}
	return resp.StatusCode, resp.Header.Get("Content-Type"), us
}

// A watch of a run that has ended, or is parked, is its state and its
// end, at once.
func TestWatchOfAnEndedOrParkedRun(t *testing.T) {
	d := fixture(t, withParkedAndInterrupted(t))
	code, ctype, us := d.watch(t, qidtest.ID[qid.Run](4).DisplayID())
	if code != http.StatusOK || ctype != "application/x-ndjson" || len(us) != 2 ||
		us[0].State == nil || us[0].State.State != "completed" || us[1].End == nil || us[1].End.Error != nil {
		t.Errorf("watch of a completed run: %d %s %+v", code, ctype, us)
	}
	_, _, us = d.watch(t, qidtest.ID[qid.Run](1).DisplayID())
	if len(us) != 2 || us[0].State == nil || us[0].State.State != "parked" || us[1].End == nil || us[1].End.Error == nil ||
		us[1].End.Error.Code != "parked" {
		t.Errorf("watch of a parked run: %+v", us)
	}
}

func TestWatchOfNoRunIsNotFound(t *testing.T) {
	d := fixture(t)
	code, body := d.status(t, wire.PathRun+"nope?watch")
	var we wire.Error
	if err := json.Unmarshal(body, &we); err != nil || code != http.StatusNotFound || we.Code != wire.CodeNotFound {
		t.Errorf("GET %snope?watch: %d %s", wire.PathRun, code, body)
	}
}

// A run another process runs is watched by its state as it changes,
// until it ends.
func TestWatchOfARunAnotherProcessRunsFollowsItToItsEnd(t *testing.T) {
	d := fixture(t, withParkedAndInterrupted(t))
	done := make(chan []wire.RunUpdate)
	go func() {
		_, _, us := d.watch(t, qidtest.ID[qid.Run](3).DisplayID())
		done <- us
	}()
	time.Sleep(300 * time.Millisecond) // a poll or so
	st, err := sqlite.Open(d.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	records := activity.Def{Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { return nil, nil }}
	e := run.New(st, run.NewRegistry(run.Workflow{Name: "remove", Version: 1, Activities: map[string]activity.Def{"records": records}}),
		run.Options{Self: live, Alive: func(o run.Owner) (bool, error) { return o == live, nil }})
	if _, err := e.Execute(actor.With(context.Background(), actor.Actor{Kind: actor.User}), qidtest.ID[qid.Run](3), nil); err != nil {
		t.Fatal(err)
	}
	select {
	case us := <-done:
		if len(us) < 3 || us[0].State == nil || us[0].State.State != "running" ||
			us[len(us)-2].State == nil || us[len(us)-2].State.State != "completed" ||
			us[len(us)-1].End == nil || us[len(us)-1].End.Error != nil {
			t.Errorf("updates = %+v, want running, then completed, then the end", us)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the watch didn't end")
	}
}
