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
	"strings"
	"testing"
	"time"

	"wisp/lib/wire"
)

// serveDoctor makes a wispd that answers version with v and doctor with d,
// on the fixture's socket, until the test ends.
func (f *daemonFixture) serveDoctor(t *testing.T, v wire.Version, d wire.Doctor) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(f.paths.Socket), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", f.paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	d.Version = v
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(wire.HeaderBuild, v.Build)
		switch r.URL.Path {
		case wire.PathVersion:
			_ = json.NewEncoder(w).Encode(v)
		case wire.PathDoctor:
			_ = json.NewEncoder(w).Encode(d)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
}

func runDoctor(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := doctorMain(context.Background(), args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func answeringVersion(pid int) wire.Version {
	v := thisBuild(pid)
	v.Started = time.Now().Add(-90 * time.Second)
	return v
}

func TestDoctorReportsAHealthyDaemon(t *testing.T) {
	f := newDaemonFixture(t, nil)
	f.serveDoctor(t, answeringVersion(4242), wire.Doctor{Schema: 7})
	f.loaded(f.self, 4242)
	code, out, errOut := runDoctor(t)
	if code != 0 {
		t.Fatalf("exit %d: %s\n%s", code, errOut, out)
	}
	for _, want := range []string{"wispd " + wire.ThisBuild() + ", pid 4242, up 1m", "launchd: running, pid 4242", "spool:", "all good"} {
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
	code, out, errOut := runDoctor(t)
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
	code, out, _ := runDoctor(t)
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	for _, want := range []string{"isn't answering", "not loaded", "line 25\n", "line 06\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "line 05") || strings.Contains(out, "all good") {
		t.Errorf("doctor shows more than the log's last 20 lines, or says all good:\n%s", out)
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
	_, out, _ := runDoctor(t)
	if want := "spool:   3 waiting, 1 being written, 2 bad"; !strings.Contains(out, want) {
		t.Errorf("doctor lacks %q:\n%s", want, out)
	}
}

func TestDoctorSaysWhenWispIsAnotherBuild(t *testing.T) {
	f := newDaemonFixture(t, nil)
	v := answeringVersion(4242)
	v.Build = "oldbuild"
	f.serveDoctor(t, v, wire.Doctor{})
	code, out, errOut := runDoctor(t)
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
	newDaemonFixture(t, nil)
	if code, _, errOut := runDoctor(t, "--bogus"); code != 1 || !strings.Contains(errOut, "usage: wisp doctor") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}

func TestDoctorAgainstARealDaemon(t *testing.T) {
	w := testDaemon(t)
	code, out, errOut := runDoctor(t)
	if code != 0 || !strings.Contains(out, "all good") {
		t.Fatalf("exit %d: %s\n%s", code, errOut, out)
	}
	if w.Fake.Kicked() != 0 {
		t.Errorf("doctor kicked launchd %d times", w.Fake.Kicked())
	}
}
