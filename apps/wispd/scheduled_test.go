package wispd

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"wisp/apps/wispd/internal/chores"
	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// Each chore's period is its Options field: one whose period is 0 has no
// timer and doesn't run at the start, and ManualChores gives none a
// timer. A poke still runs a chore, as the snapshot chore, which has no
// period, runs only when poked.
func TestEachChoreRunsOnItsOwnTimerUnlessManual(t *testing.T) {
	nothing := func(context.Context) error { return nil }
	cs := []chores.Chore{
		{Name: "status", AtStart: true, Run: nothing},
		{Name: "notify", AtStart: true, Run: nothing},
		{Name: "events", AtStart: true, Run: nothing},
		{Name: "backup", AtStart: true, Run: nothing},
		chores.Snapshot(func(context.Context) {}),
	}
	opts := Options{StatusEvery: 5 * time.Second, NotifyEvery: 0, EventsEvery: time.Hour, BackupEvery: time.Hour}
	type timer struct {
		every   time.Duration
		atStart bool
		after   time.Duration
	}
	read := func(cs []chores.Chore) map[string]timer {
		out := map[string]timer{}
		for _, c := range cs {
			out[c.Name] = timer{c.Every, c.AtStart, c.After}
		}
		return out
	}
	want := map[string]timer{
		"status": {5 * time.Second, true, 0}, "notify": {}, "events": {time.Hour, true, 0},
		"backup": {time.Hour, true, 0}, "snapshot": {0, false, chores.SnapshotAfter},
	}
	got := read(timed(opts, cs))
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s: %+v, want %+v", name, got[name], w)
		}
	}
	opts.ManualChores = true
	got = read(timed(opts, cs))
	for name := range want {
		w := timer{}
		if name == "snapshot" {
			w.after = chores.SnapshotAfter
		}
		if got[name] != w {
			t.Errorf("manual chores: %s: %+v, want %+v", name, got[name], w)
		}
	}
}

// POST /v1/snapshot pokes the snapshot chore, which captures every
// session 500 ms after the last post: five posts are one capture. A
// poke isn't a timer, so it runs with ManualChores too.
func TestASnapshotPostCapturesOnceAfterTheLast(t *testing.T) {
	p := clienttest.Paths(t)
	opts := options(t, p)
	opts.ManualChores = true
	var captures atomic.Int32
	opts.Snapshot = func() { captures.Add(1) }
	start(t, opts)
	c := client.New(p.Socket, client.WithBuild(opts.Build))
	for range 5 {
		if err := c.Do(context.Background(), 5*time.Second, http.MethodPost, wire.PathSnapshot, wire.Snapshot{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "no capture after the posts", func() bool { return captures.Load() > 0 })
	time.Sleep(chores.SnapshotAfter + 100*time.Millisecond)
	if n := captures.Load(); n != 1 {
		t.Errorf("%d captures, want 1", n)
	}
}

// wispd takes the day's backup as it starts, and hourly: a wispd whose
// chores are manual, as a sandbox test's, takes none.
func TestWispdTakesTheDailyBackupAsItStartsUnlessManual(t *testing.T) {
	for _, manual := range []bool{false, true} {
		p := clienttest.Paths(t)
		opts := options(t, p)
		at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.Local)
		opts.Now = func() time.Time { return at }
		opts.BackupEvery, opts.ManualChores = time.Hour, manual
		r := start(t, opts)
		backup := filepath.Join(sqlite.BackupDir(p.DB), "wisp-2026-12-14.db")
		if !manual {
			eventually(t, "no daily backup", func() bool { _, err := os.Stat(backup); return err == nil })
		}
		r.cancel()
		if err := r.result(t); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(backup); manual && err == nil {
			t.Error("manual chores: a backup was taken")
		}
	}
}

// A config.toml changed to one that doesn't decode keeps wispd's previous
// config, and GET /v1/doctor reports it until it decodes again.
func TestDoctorReportsAConfigThatNoLongerDecodes(t *testing.T) {
	p := clienttest.Paths(t)
	opts := options(t, p)
	opts.ConfigEvery = tick
	write := func(content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(opts.ConfigPath), 0o700); err != nil {
			t.Fatal(err)
		}
		tmp := opts.ConfigPath + ".new"
		if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, opts.ConfigPath); err != nil { // a new inode
			t.Fatal(err)
		}
	}
	write("tasks_dir = \"~/tasks\"\n")
	start(t, opts)
	c := client.New(p.Socket, client.WithBuild(opts.Build))
	doctor := func() wire.Doctor {
		t.Helper()
		var d wire.Doctor
		if err := c.Do(context.Background(), 5*time.Second, http.MethodGet, wire.PathDoctor, nil, &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	if d := doctor(); d.Config != nil {
		t.Fatalf("Config = %+v at the start, want none", d.Config)
	}
	write("tasks_dir = [\n")
	eventually(t, "doctor doesn't report the bad config", func() bool { return doctor().Config != nil })
	if d := doctor(); d.Config.Error == "" || !strings.Contains(d.Config.Error, "toml") {
		t.Errorf("Config = %+v, want the decode error", d.Config)
	}
	write("tasks_dir = \"~/fixed\"\n")
	eventually(t, "doctor still reports the config once it decodes", func() bool { return doctor().Config == nil })
}
