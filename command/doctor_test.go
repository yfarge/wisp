package command

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"wisp/lib/gateway/process"
	"wisp/lib/testkit"
	"wisp/lib/wire"
)

// serveDoctor makes a wispd that answers version with v and doctor with d,
// on the fixture's socket, until the test ends.
func (f *daemonFixture) serveDoctor(t *testing.T, v wire.Version, d wire.Doctor) {
	t.Helper()
	d.Version = v
	f.serveDoctorReply(t, v, func(w http.ResponseWriter) { _ = json.NewEncoder(w).Encode(d) })
}

// serveDoctorReply is serveDoctor with the doctor reply written by reply.
func (f *daemonFixture) serveDoctorReply(t *testing.T, v wire.Version, reply func(http.ResponseWriter)) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(f.paths.Socket), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", f.paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(wire.HeaderBuild, v.Build)
		switch r.URL.Path {
		case wire.PathVersion:
			_ = json.NewEncoder(w).Encode(v)
		case wire.PathDoctor:
			reply(w)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
}

// doctorNow is the clock doctor runs by.
var doctorNow = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

func (f *daemonFixture) runDoctor(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	return runDoctorAs(t, f.self, args...)
}

// runDoctorAs runs wisp doctor as the wisp at self.
func runDoctorAs(t *testing.T, self string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := doctorMain(context.Background(), args, &stdout, &stderr, func() time.Time { return doctorNow }, self)
	return code, stdout.String(), stderr.String()
}

func answeringVersion(pid int) wire.Version {
	v := thisBuild(pid)
	v.Started = doctorNow.Add(-90 * time.Second)
	return v
}

func TestDoctorReportsAHealthyDaemon(t *testing.T) {
	f := newDaemonFixture(t, nil)
	f.serveDoctor(t, answeringVersion(4242), wire.Doctor{Schema: 7})
	f.loaded(f.self, 4242)
	code, out, errOut := f.runDoctor(t)
	if code != 0 {
		t.Fatalf("exit %d: %s\n%s", code, errOut, out)
	}
	for _, want := range []string{"wispd " + wire.ThisBuild() + ", pid 4242, up 1m30s", "launchd: running, pid 4242", "spool:", "all good"} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "wisp is ") {
		t.Errorf("doctor says wisp is another build:\n%s", out)
	}
	if f.launchctl.Kicked() != 0 {
		t.Errorf("doctor kicked launchd %d times", f.launchctl.Kicked())
	}
}

func TestDoctorListsParkedRuns(t *testing.T) {
	f := newDaemonFixture(t, nil)
	f.serveDoctor(t, answeringVersion(4242), wire.Doctor{
		Parked:      []wire.Run{{ID: "r1", DisplayID: "r-1abc", Workflow: "add", Task: "feat-x", State: "parked", Reason: "the push was refused"}},
		Interrupted: []wire.Run{{ID: "r2", DisplayID: "r-2def", Workflow: "remove", Task: "other", State: "interrupted"}},
	})
	code, out, errOut := f.runDoctor(t)
	if code != 0 {
		t.Fatalf("exit %d: %s\n%s", code, errOut, out)
	}
	for _, want := range []string{
		"parked: r-1abc add feat-x: the push was refused; wisp workflow show r-1abc\n",
		"interrupted: r-2def remove other: ",
		"; wisp workflow show r-2def\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "all good") {
		t.Errorf("doctor says all good with runs to report:\n%s", out)
	}
}

func TestDoctorReportsADownDaemonWithTheLogTail(t *testing.T) {
	f := newDaemonFixture(t, nil)
	f.writeLog(t, 25)
	code, out, _ := f.runDoctor(t)
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	for _, want := range []string{"isn't answering", "not loaded", "line 25\n", "line 16\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "line 15") || strings.Contains(out, "all good") {
		t.Errorf("doctor shows more than the log's last 10 lines, or says all good:\n%s", out)
	}
	if f.launchctl.Kicked() != 0 {
		t.Errorf("doctor kicked launchd %d times; it must report a down wispd, not start it", f.launchctl.Kicked())
	}
}

func TestDoctorCountsTheSpool(t *testing.T) {
	f := newDaemonFixture(t, nil)
	f.serveDoctor(t, answeringVersion(4242), wire.Doctor{})
	for name, n := range map[string]int{"new": 3, "tmp": 1, "bad": 2} {
		dir := filepath.Join(f.paths.Spool, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for i := range n {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("e%d.json", i)), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	_, out, _ := f.runDoctor(t)
	if want := "spool:   3 waiting, 1 being written, 2 bad"; !strings.Contains(out, want) {
		t.Errorf("doctor lacks %q:\n%s", want, out)
	}
}

func TestDoctorSaysWhenWispIsAnotherBuild(t *testing.T) {
	f := newDaemonFixture(t, nil)
	v := answeringVersion(4242)
	v.Build = "oldbuild"
	f.serveDoctor(t, v, wire.Doctor{})
	code, out, errOut := f.runDoctor(t)
	if code != 0 {
		t.Fatalf("exit %d: %s\n%s", code, errOut, out)
	}
	for _, want := range []string{"wispd oldbuild, pid 4242", "wisp is " + wire.ThisBuild()} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "all good") {
		t.Errorf("doctor says all good for a wispd of another build:\n%s", out)
	}
}

func TestDoctorTakesNoArguments(t *testing.T) {
	f := newDaemonFixture(t, nil)
	if code, _, errOut := f.runDoctor(t, "--bogus"); code != 1 || !strings.Contains(errOut, "usage: wisp doctor") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}

func TestDoctorAgainstARealDaemon(t *testing.T) {
	w := testkit.Daemon(t)
	w.Fake.Answer("print", loadedPrint(process.Self(), 4242), 0)
	code, out, errOut := runDoctorAs(t, process.Self())
	if code != 0 || !strings.Contains(out, "all good") {
		t.Fatalf("exit %d: %s\n%s", code, errOut, out)
	}
	if w.Fake.Kicked() != 0 {
		t.Errorf("doctor kicked launchd %d times", w.Fake.Kicked())
	}
}

// A wispd that refuses doctor over a skew still gets the skew and its fix
// printed.
func TestDoctorPrintsTheSkewWhenWispdRefusesDoctor(t *testing.T) {
	f := newDaemonFixture(t, nil)
	v := answeringVersion(4242)
	v.Build = "oldbuild"
	f.serveDoctorReply(t, v, func(w http.ResponseWriter) {
		w.Header().Set(wire.HeaderMinAPI, "1")
		w.Header().Set(wire.HeaderAPI, strconv.Itoa(wire.API))
		w.WriteHeader(http.StatusUpgradeRequired)
	})
	code, out, _ := f.runDoctor(t)
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	for _, want := range []string{"wisp is " + wire.ThisBuild(), "\nwarning: wispd is build oldbuild, this wisp is build " + wire.ThisBuild() + "; when launchd runs this wisp"} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor lacks %q:\n%s", want, out)
		}
	}
}

func TestDoctorIsNotAllGoodWithBadSpoolEvents(t *testing.T) {
	f := newDaemonFixture(t, nil)
	f.serveDoctor(t, answeringVersion(4242), wire.Doctor{})
	f.loaded(f.self, 4242)
	bad := filepath.Join(f.paths.Spool, "bad")
	if err := os.MkdirAll(bad, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, "e.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, out, _ := f.runDoctor(t)
	if strings.Contains(out, "all good") || !strings.Contains(out, "1 bad") {
		t.Errorf("doctor with a bad spool event:\n%s", out)
	}
}

func TestDoctorIsNotAllGoodWhenLaunchdDoesntHaveTheAgent(t *testing.T) {
	f := newDaemonFixture(t, nil) // launchctl print says not loaded
	f.serveDoctor(t, answeringVersion(4242), wire.Doctor{})
	_, out, _ := f.runDoctor(t)
	if strings.Contains(out, "all good") || !strings.Contains(out, "not loaded") {
		t.Errorf("doctor with launchd's agent not loaded:\n%s", out)
	}
}

// A failing consumer is printed with since when and its error, and doctor
// exits 1 (Decision 39).
func TestDoctorReportsAFailingConsumer(t *testing.T) {
	f := newDaemonFixture(t, nil)
	since := doctorNow.Add(-10 * time.Minute)
	f.serveDoctor(t, answeringVersion(4242), wire.Doctor{
		Consumers: []wire.Consumer{{Name: "status/notify", FailingSince: since, Error: "event 7 (status.changed): it broke"}},
	})
	f.loaded(f.self, 4242)
	code, out, errOut := f.runDoctor(t)
	if code != 1 {
		t.Errorf("exit %d, want 1: %s", code, errOut)
	}
	if want := "consumer status/notify failing since " + since.Local().Format("Jan 2 15:04:05") + ": event 7 (status.changed): it broke\n"; !strings.Contains(out, want) {
		t.Errorf("doctor lacks %q:\n%s", want, out)
	}
	if strings.Contains(out, "all good") {
		t.Errorf("doctor says all good with a failing consumer:\n%s", out)
	}
}

// A config.toml that wispd couldn't read again is printed, saying who
// keeps the config before it, and doctor exits 1 (Decision 39; F12).
func TestDoctorReportsABadConfig(t *testing.T) {
	f := newDaemonFixture(t, nil)
	f.serveDoctor(t, answeringVersion(4242), wire.Doctor{
		Config: &wire.ConfigError{Error: "decode /h/.config/wisp/config.toml: toml: line 1: expected value"},
	})
	f.loaded(f.self, 4242)
	code, out, errOut := f.runDoctor(t)
	if code != 1 {
		t.Errorf("exit %d, want 1: %s", code, errOut)
	}
	if want := "config.toml: decode /h/.config/wisp/config.toml: toml: line 1: expected value (wispd's chores keep the previous one; commands fail until it's fixed)\n"; !strings.Contains(out, want) {
		t.Errorf("doctor lacks %q:\n%s", want, out)
	}
	if strings.Contains(out, "all good") {
		t.Errorf("doctor says all good with a bad config:\n%s", out)
	}
}
