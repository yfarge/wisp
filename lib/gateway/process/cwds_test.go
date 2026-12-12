package process

import (
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

func TestParseCwdsReadsLsofFields(t *testing.T) {
	out := "p123\nfcwd\nn/w/tasks/feat\np456\nfcwd\nn/Users/me/code app\np789\n"
	want := map[int]string{123: "/w/tasks/feat", 456: "/Users/me/code app"}
	got := ParseCwds([]byte(out))
	if len(got) != len(want) {
		t.Fatalf("ParseCwds = %v, want %v", got, want)
	}
	for pid, cwd := range want {
		if got[pid] != cwd {
			t.Errorf("pid %d: %q, want %q", pid, got[pid], cwd)
		}
	}
	if got := ParseCwds(nil); len(got) != 0 {
		t.Errorf("no output: %v", got)
	}
}

// The test reads the folder of a cat it starts itself in a temp folder,
// then closes its input so it exits; it signals nothing.
func TestParseCwdsOfAProcess(t *testing.T) {
	if _, err := exec.LookPath("lsof"); err != nil {
		t.Skip("no lsof")
	}
	dir := t.TempDir()
	cmd := exec.Command("cat")
	cmd.Dir = dir
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	out, err := Cwds([]string{strconv.Itoa(pid)})
	in.Close()
	if werr := cmd.Wait(); werr != nil {
		t.Errorf("cat: %v", werr)
	}
	if err != nil {
		t.Fatalf("lsof: %v", err)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := ParseCwds(out)[pid]; got != real {
		t.Errorf("cwd of %d = %q, want %q", pid, got, real)
	}
}
