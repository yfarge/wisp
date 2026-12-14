//go:build wisptest

package wispd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/common/errs"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// startTestRun posts test/steps for task, writing in dir, with env as the
// client's environment, and gives its id, or the error.
func startTestRun(p client.Paths, task, dir string, env ...string) (string, error) {
	var got wire.Started
	err := client.New(p.Socket).Do(context.Background(), client.CommandBudget, http.MethodPost, wire.PathTestRun,
		wire.TestRun{RunCommand: wire.RunCommand{Env: append([]string{"PATH=" + os.Getenv("PATH")}, env...)}, Task: task, Dir: dir}, &got)
	return got.ID, err
}

// watchRun reads GET /v1/runs/{id}?watch until it closes, each line as
// stream: line, and its end (nil when it closed without one).
func watchRun(t *testing.T, p client.Paths, id string) ([]string, *wire.End) {
	t.Helper()
	c := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var dl net.Dialer
		return dl.DialContext(ctx, "unix", p.Socket)
	}}}
	req, err := http.NewRequest(http.MethodGet, "http://wispd"+wire.PathRun+id+"?watch", nil)
	if err != nil {
		t.Error(err)
		return nil, nil
	}
	req.Header.Set(wire.HeaderBuild, "b-test")
	req.Header.Set(wire.HeaderAPI, strconv.Itoa(wire.API))
	resp, err := c.Do(req)
	if err != nil {
		t.Error(err)
		return nil, nil
	}
	defer resp.Body.Close()
	var lines []string
	var end *wire.End
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		var u wire.RunUpdate
		if err := json.Unmarshal(sc.Bytes(), &u); err != nil {
			t.Errorf("not an update: %q", sc.Text())
			continue
		}
		if u.Line != "" {
			lines = append(lines, u.Stream+": "+u.Line)
		}
		if u.End != nil {
			end = u.End
		}
	}
	return lines, end
}

// endedRun waits until the run id has ended, read through GET
// /v1/runs/{id}.
func endedRun(t *testing.T, p client.Paths, id string) {
	t.Helper()
	eventually(t, "the run to end", func() bool {
		var got wire.Run
		err := client.New(p.Socket).Do(context.Background(), client.CommandBudget, http.MethodGet, wire.PathRun+id, nil, &got)
		return err == nil && (got.State == string(run.Completed) || got.State == string(run.Failed) || got.State == string(run.Cancelled))
	})
}

// A test run started through wispd runs there as its caller, with the
// client's environment, and its watch gives each step's lines on their
// streams, then its end: even a watch that comes only once the run has
// ended, as a client's may after a quick run.
func TestATestRunRunsInWispdWithTheClientsEnvironment(t *testing.T) {
	p := clienttest.Paths(t)
	start(t, options(t, p))
	dir := t.TempDir()
	id, err := startTestRun(p, "feat-x", dir, "WISP_TEST_TOKEN=from-the-cli")
	if err != nil {
		t.Fatal(err)
	}
	endedRun(t, p, id)
	lines, end := watchRun(t, p, id)
	if end == nil || end.Error != nil {
		t.Fatalf("end = %+v, want completed; lines %q", end, lines)
	}
	for _, s := range []string{"step1", "step4"} {
		f := filepath.Join(dir, s)
		if !slices.Contains(lines, "err: wisp: wrote "+f) || !slices.Contains(lines, "out: wrote "+f) {
			t.Errorf("lines = %q, want %s's on each stream", lines, s)
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, "step1"))
	if err != nil || string(b) != "caller=user task= secret= token=from-the-cli mark=\n" {
		t.Errorf("step1 wrote %q (%v), want the user and the client's token", b, err)
	}
}

// The failpoint comes from the client's environment, not wispd's.
func TestTheFailpointComesFromTheClientsEnvironment(t *testing.T) {
	p := clienttest.Paths(t)
	start(t, options(t, p))
	id, err := startTestRun(p, "feat-x", t.TempDir(), "WISP_FAIL_ACTIVITY=test/steps/step2=conflict")
	if err != nil {
		t.Fatal(err)
	}
	if _, end := watchRun(t, p, id); end == nil || end.Error == nil || end.Error.Message != "failpoint: test/steps/step2 found a conflict" {
		t.Errorf("end = %+v, want the failpoint's conflict", end)
	}
}

// Asked to restart, wispd lets each run finish its activity, serving
// meanwhile and starting no run, then leaves it running with no owner,
// for the next wispd, and exits to restart.
func TestARestartReleasesTheRunsWhileServing(t *testing.T) {
	p := clienttest.Paths(t)
	r := start(t, options(t, p))
	id, err := startTestRun(p, "feat-x", t.TempDir(), "WISP_FAIL_ACTIVITY=test/steps/step1=pause")
	if err != nil {
		t.Fatal(err)
	}
	var paused string
	eventually(t, "step1 paused", func() bool {
		m, _ := filepath.Glob(filepath.Join(p.Dir, "paused-*"))
		if len(m) == 1 {
			paused = m[0]
		}
		return paused != ""
	})
	watched := make(chan *wire.End, 1)
	go func() {
		_, end := watchRun(t, p, id)
		watched <- end
	}()
	if err := client.New(p.Socket).Do(context.Background(), client.CommandBudget, http.MethodPost, wire.PathRestart, nil, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if !healthy(t, p.Socket) {
		t.Error("wispd stopped serving while its run finished its activity")
	}
	_, err = startTestRun(p, "other", t.TempDir())
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != string(errs.Conflict) || we.Message != "wispd is restarting; try again in a moment" {
		t.Errorf("a start while restarting = %v, want the conflict", err)
	}
	if err := os.Remove(paused); err != nil {
		t.Fatal(err)
	}
	if err := r.result(t); !errors.Is(err, ErrRestart) {
		t.Fatalf("Run = %v, want ErrRestart", err)
	}
	if end := <-watched; end != nil {
		t.Errorf("the watch ended with %+v, want no end: the run goes on in the next wispd", end)
	}
	st, err := sqlite.Open(p.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	got, err := run.Find(st.DB, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != run.Running || got.Owner != (run.Owner{}) || got.Activities[0].State != activity.Done ||
		got.Activities[1].State != activity.Pending {
		t.Errorf("the run = %s, owner %+v, %v; want running, no owner, step1 done, step2 not begun", got.State, got.Owner,
			strings.Join([]string{string(got.Activities[0].State), string(got.Activities[1].State)}, " "))
	}
}

// A stop (ctx ending: logout, a SIGTERM) while a restart waits for its
// runs bounds the wait by ReleaseWait: a run still in its activity is left
// for the next wispd.
func TestAStopDuringARestartsReleaseWaitsReleaseWaitAtMost(t *testing.T) {
	p := clienttest.Paths(t)
	opts := options(t, p)
	opts.ReleaseWait = 200 * time.Millisecond
	r := start(t, opts)
	if _, err := startTestRun(p, "feat-x", t.TempDir(), "WISP_FAIL_ACTIVITY=test/steps/step1=pause"); err != nil {
		t.Fatal(err)
	}
	var paused string
	eventually(t, "step1 paused", func() bool {
		m, _ := filepath.Glob(filepath.Join(p.Dir, "paused-*"))
		if len(m) == 1 {
			paused = m[0]
		}
		return paused != ""
	})
	t.Cleanup(func() { _ = os.Remove(paused) }) // the paused activity ends with the test
	if err := client.New(p.Socket).Do(context.Background(), client.CommandBudget, http.MethodPost, wire.PathRestart, nil, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond) // the restart is waiting for the run
	r.cancel()
	if err := r.result(t); err != nil && !errors.Is(err, ErrRestart) {
		t.Errorf("Run = %v, want it to return", err)
	}
}

// A watch of a run wispd has released to restart answers its headers at
// once, though it has no update to send, so a client waiting for them
// doesn't take wispd for gone and ask again and again.
func TestAWatchOfARunReleasedForARestartAnswersAtOnce(t *testing.T) {
	p := clienttest.Paths(t)
	r := start(t, options(t, p))
	pause := "WISP_FAIL_ACTIVITY=test/steps/step1=pause"
	one, err := startTestRun(p, "one", t.TempDir(), pause)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := startTestRun(p, "two", t.TempDir(), pause); err != nil {
		t.Fatal(err)
	}
	eventually(t, "both runs paused", func() bool {
		m, _ := filepath.Glob(filepath.Join(p.Dir, "paused-*"))
		return len(m) == 2
	})
	c := client.New(p.Socket, client.WithBuild("b-test"))
	got, err := c.Run(context.Background(), client.CommandBudget, one)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // the other run's activity ends with the test
		m, _ := filepath.Glob(filepath.Join(p.Dir, "paused-*"))
		for _, f := range m {
			_ = os.Remove(f)
		}
		_ = r.result(t)
	})
	if err := c.Do(context.Background(), client.CommandBudget, http.MethodPost, wire.PathRestart, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(p.Dir, "paused-"+got.DisplayID)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "run one released", func() bool {
		got, err := c.Run(context.Background(), client.CommandBudget, one)
		return err == nil && got.State == "interrupted"
	})
	h := &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: time.Second,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dl net.Dialer
			return dl.DialContext(ctx, "unix", p.Socket)
		}}}
	req, err := http.NewRequest(http.MethodGet, "http://wispd"+wire.PathRun+one+"?watch", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(wire.HeaderBuild, "b-test")
	req.Header.Set(wire.HeaderAPI, strconv.Itoa(wire.API))
	resp, err := h.Do(req)
	if err != nil {
		t.Fatalf("the watch of a released run: %v, want its headers at once", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("the watch answered %d, want 200", resp.StatusCode)
	}
}
