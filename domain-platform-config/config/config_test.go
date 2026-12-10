package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/BurntSushi/toml"
)

func writeFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadMissingFileIsEmpty(t *testing.T) {
	f, err := Load(filepath.Join(t.TempDir(), "nope.toml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	var windows []struct{ Name string }
	defined, err := f.Decode("windows", &windows)
	if err != nil || defined {
		t.Fatalf("Decode on empty file = (%v, %v), want (false, nil)", defined, err)
	}
	if got := f.Undecoded(); len(got) != 0 {
		t.Fatalf("Undecoded = %v, want none", got)
	}
}

func TestLoadBadTOMLReturnsDecodeError(t *testing.T) {
	path := writeFile(t, "this is = = not toml")
	_, want := toml.DecodeFile(path, &map[string]any{})
	_, got := Load(path)
	if got == nil || want == nil || got.Error() != want.Error() {
		t.Fatalf("Load error = %v, want %v", got, want)
	}
}

func TestDecodeMarksKeysDecoded(t *testing.T) {
	path := writeFile(t, `
tasks_dir = "~/t"
[[windows]]
name = "a"
command = "x"
[exec]
shell = "sh"
[restore]
auto = true
`)
	f, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	var windows []struct{ Name, Command string }
	defined, err := f.Decode("windows", &windows)
	if err != nil || !defined || len(windows) != 1 || windows[0].Name != "a" {
		t.Fatalf("windows = (%v, %v, %+v)", defined, err, windows)
	}
	var exec struct{ Shell string }
	if defined, err := f.Decode("exec", &exec); err != nil || !defined || exec.Shell != "sh" {
		t.Fatalf("exec = (%v, %v, %+v)", defined, err, exec)
	}
	if defined, _ := f.Decode("missing", &exec); defined {
		t.Fatal("missing key reported defined")
	}
	want := []string{"tasks_dir", "restore", "restore.auto"}
	got := f.Undecoded()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Undecoded = %v, want %v", got, want)
	}
}

func TestUndecodedNestedKey(t *testing.T) {
	path := writeFile(t, "[repos.backend]\nsetup = [\"a\"]\nstup = []\n")
	f, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	var repos map[string]struct{ Setup []string }
	if _, err := f.Decode("repos", &repos); err != nil {
		t.Fatal(err)
	}
	if got, want := f.Undecoded(), []string{"repos.backend.stup"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Undecoded = %v, want %v", got, want)
	}
}

// Undecoded must match what toml.MetaData.Undecoded reports for the same
// file decoded into one struct, so the warnings stay as they are today.
func TestUndecodedMatchesWholeFileDecode(t *testing.T) {
	path := writeFile(t, `
tasks_dir = "~/t"
bogus = 1
[exec]
shell = "sh"
shel = "typo"
[repos.backend]
setup = ["a"]
stup = []
[[windows]]
name = "a"
colour = "red"
[extra.deep]
k = 1
`)
	type windowT struct{ Name string }
	type execT struct{ Shell string }
	type repoT struct{ Setup []string }
	var whole struct {
		TasksDir string           `toml:"tasks_dir"`
		Exec     execT            `toml:"exec"`
		Repos    map[string]repoT `toml:"repos"`
		Windows  []windowT        `toml:"windows"`
	}
	meta, err := toml.DecodeFile(path, &whole)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, k := range meta.Undecoded() {
		want = append(want, k.String())
	}

	f, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	var s string
	var e execT
	var r map[string]repoT
	var w []windowT
	for key, v := range map[string]any{"tasks_dir": &s, "exec": &e, "repos": &r, "windows": &w} {
		if defined, err := f.Decode(key, v); err != nil || !defined {
			t.Fatalf("Decode %s = (%v, %v)", key, defined, err)
		}
	}
	if got := f.Undecoded(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Undecoded = %v, want %v", got, want)
	}
	if len(want) == 0 {
		t.Fatal("test file should have undecoded keys")
	}
}

func TestExpandTilde(t *testing.T) {
	cases := map[string]string{
		"~/x/y":  "/home/u/x/y",
		"~":      "/home/u",
		"/abs":   "/abs",
		"~other": "~other",
		"":       "",
	}
	for in, want := range cases {
		if got := ExpandTilde(in, "/home/u"); got != want {
			t.Errorf("ExpandTilde(%q) = %q, want %q", in, got, want)
		}
	}
}
