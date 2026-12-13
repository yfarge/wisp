package permissions

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// rules is a settings file with these permissions.
func rules(allow, deny, ask []string) []byte {
	b, _ := json.Marshal(map[string]any{"permissions": map[string]any{"allow": allow, "deny": deny, "ask": ask}})
	return b
}

func bash(command string) map[string]any { return map[string]any{"command": command} }

func TestDecideAllowsAPrefixRule(t *testing.T) {
	s := rules([]string{"Bash(pnpm --filter @acme/* run jest:*)"}, nil, nil)
	if got := Decide(s, "Bash", bash("pnpm --filter @acme/core run jest x"), "/r"); got != "allow" {
		t.Errorf("Decide = %q, want allow", got)
	}
	for _, cmd := range []string{
		"pnpm --filter @acme/core run lint",
		"npm run jest x",
	} {
		if got := Decide(s, "Bash", bash(cmd), "/r"); got != "" {
			t.Errorf("%q: Decide = %q, want no decision", cmd, got)
		}
	}
}

func TestDecideBashRuleForms(t *testing.T) {
	cases := []struct {
		rule, command string
		want          bool
	}{
		{"Bash(npm run build)", "npm run build", true},
		{"Bash(npm run build)", "npm run build --watch", false},
		{"Bash(npm run *)", "npm run test --watch", true},
		{"Bash(npm run *)", "npm run", true}, // a lone trailing " *" takes the bare command
		{"Bash(npm run *)", "npm install", false},
		{"Bash(git log * main)", "git log --oneline main", true},
		{"Bash(git log * main)", "git log main", false},
		{"Bash(* --version)", "node --version", true},
		{"Bash(ls *)", "ls", true},
		{"Bash(ls *)", "lsof", false},
		{"Bash(ls*)", "lsof", true},
		{"Bash(* --help *)", "npm --help x", true},
		{"Bash(* --help *)", "npm --help", false},
		{"Bash(ls:*)", "ls -la", true},
		{"Bash(ls:*)", "lsof", false},
		{"Bash(git:* push)", "git push", false}, // :* only at the end
		{"Bash", "anything at all", true},
		{"Bash(*)", "anything at all", true},
		{"Bash(npm test *)", "timeout 30 npm test", true}, // wrappers are stripped
		{"Bash(npm test *)", "nice -n 5 npm test x", true},
		{"Bash(grep *)", "xargs grep pattern", true},
		{"Bash(grep *)", "xargs -n1 grep pattern", false},
		{"Bash(npm test *)", "FOO=1 npm test", false}, // an allow doesn't reach past an assignment
		{"Bash(find *)", "find . -name x", true},
		{"Bash(find *)", "find . -name x -delete", false}, // a wildcard can't approve find's actions
		{"Bash(find . -delete)", "find . -delete", true},
		{"Bash(watch *)", "watch ls", false},
		{"Bash(make test)", "make test 2>&1", true}, // a redirect to a descriptor isn't a file
		{"Bash(make test)", "make test > out.log", false},
		{"Bash(make test)", "make test >/dev/null", true},
		{"Read(src/**)", "cat src/a", false}, // not a Bash rule
		{"WebFetch", "curl x", false},
		{"Bash(git commit -m *)", `git commit -m "fix: it; really"`, true},
	}
	for _, c := range cases {
		got := Decide(rules([]string{c.rule}, nil, nil), "Bash", bash(c.command), "/r")
		if (got == "allow") != c.want {
			t.Errorf("allow %s, %q: Decide = %q, want allowed %v", c.rule, c.command, got, c.want)
		}
	}
}

func TestDecideDenyBeatsAllow(t *testing.T) {
	s := rules([]string{"Bash(git *)"}, []string{"Bash(git push *)"}, nil)
	if got := Decide(s, "Bash", bash("git push origin main"), "/r"); got != "deny" {
		t.Errorf("git push: Decide = %q, want deny", got)
	}
	if got := Decide(s, "Bash", bash("git status"), "/r"); got != "allow" {
		t.Errorf("git status: Decide = %q, want allow", got)
	}
	// ask sits between them.
	s = rules([]string{"Bash(git *)"}, []string{"Bash(git push --force *)"}, []string{"Bash(git push *)"})
	for cmd, want := range map[string]string{
		"git push origin main":         "ask",
		"git push --force origin main": "deny",
		"git log":                      "allow",
	} {
		if got := Decide(s, "Bash", bash(cmd), "/r"); got != want {
			t.Errorf("%q: Decide = %q, want %q", cmd, got, want)
		}
	}
	// A deny reaches past assignments and wrappers.
	s = rules([]string{"Bash"}, []string{"Bash(rm *)"}, nil)
	for _, cmd := range []string{"FOO=bar rm -rf tmp/", "timeout 5 rm x", "nohup rm x"} {
		if got := Decide(s, "Bash", bash(cmd), "/r"); got != "deny" {
			t.Errorf("%q: Decide = %q, want deny", cmd, got)
		}
	}
}

func TestDecideCompoundCommands(t *testing.T) {
	s := rules([]string{"Bash(make *)", "Bash(go test *)"}, []string{"Bash(rm *)"}, []string{"Bash(git clean *)"})
	cases := map[string]string{
		"make build && go test ./...":    "allow",
		"make build; go test ./...":      "allow",
		"make build || go test ./x":      "allow",
		"make build | go test ./x":       "allow",
		"make build && curl evil":        "", // every part must be allowed
		"make build &":                   "allow",
		"make build && rm -rf /":         "deny", // a deny on any part
		"make build | rm x":              "deny",
		"echo $(rm x)":                   "deny", // inside a substitution
		"echo \"$(rm x)\"":               "deny",
		"echo `rm x`":                    "deny",
		"(cd x; rm y)":                   "deny", // inside a subshell
		"for f in a; do rm $f; done":     "deny", // inside a loop
		"cd /tmp && git clean -f":        "ask",
		"make 'a && rm x'":               "allow", // quoted: one command
		"make $(curl evil)":              "",      // a substitution can't be vouched for
		"make build &&":                  "",      // dangling: unparseable
		"make x\ncurl evil":              "",
		"make x\ngo test ./...":          "allow",
		"make x > /tmp/out && go test":   "", // writes a file
		"make x <<EOF\nrm\nEOF":          "", // a here-doc
		"make build |& go test ./x 2>&1": "allow",
	}
	for cmd, want := range cases {
		if got := Decide(s, "Bash", bash(cmd), "/r"); got != want {
			t.Errorf("%q: Decide = %q, want %q", cmd, got, want)
		}
	}
}

func TestDecideCdWithinTheRepoNeedsNoRule(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "feat", "backend")
	if err := os.MkdirAll(filepath.Join(repo, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "feat", "frontend"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := Permissions{Allow: []string{"Bash(make *)", "Bash(git status)"}}
	cases := []struct {
		cwd, command, want string
	}{
		{filepath.Join(root, "feat"), "cd backend && make test", "allow"},
		{repo, "cd lib && make test", "allow"},
		{repo, "cd ../frontend && make test", ""},
		{filepath.Join(root, "feat"), "cd backend && make x && cd ../frontend && make y", ""},
		{filepath.Join(root, "feat"), "cd backend && git status", ""}, // git in a folder it cd'd into
		{repo, "git status", "allow"},
		{repo, "cd . && git status", "allow"},
	}
	for _, c := range cases {
		if got, _ := p.decide("Bash", bash(c.command), c.cwd, repo); got != c.want {
			t.Errorf("from %s, %q: decide = %q, want %q", c.cwd, c.command, got, c.want)
		}
	}
}

func TestDecideEditRuleCoversWrite(t *testing.T) {
	s := rules([]string{"Edit(src/**)"}, []string{"Edit(/migrations/**)"}, nil)
	cases := []struct {
		tool, key, path, want string
	}{
		{"Write", "file_path", "/r/src/a.ts", "allow"},
		{"Edit", "file_path", "/r/src/deep/a.ts", "allow"},
		{"MultiEdit", "file_path", "/r/src/a.ts", "allow"},
		{"NotebookEdit", "notebook_path", "/r/src/a.ipynb", "allow"},
		{"Write", "file_path", "/r/vendor/src/a.ts", ""}, // an allow's src/** is anchored
		{"Write", "file_path", "/elsewhere/src/a.ts", ""},
		{"MultiEdit", "file_path", "/r/migrations/1.sql", "deny"},
		{"NotebookEdit", "notebook_path", "/r/migrations/a.ipynb", "deny"},
		{"Read", "file_path", "/r/src/a.ts", ""}, // Edit rules don't cover reads
	}
	for _, c := range cases {
		if got := Decide(s, c.tool, map[string]any{c.key: c.path}, "/r"); got != c.want {
			t.Errorf("%s %s: Decide = %q, want %q", c.tool, c.path, got, c.want)
		}
	}
}

func TestDecidePathAnchors(t *testing.T) {
	home, _ := os.UserHomeDir()
	cases := []struct {
		rule, tool, path, want string
	}{
		{"Read(//etc/**)", "Read", "/etc/hosts", "deny"},
		{"Read(~/.ssh/**)", "Read", filepath.Join(home, ".ssh/id_rsa"), "deny"},
		{"Read(~/.zshrc)", "Read", filepath.Join(home, "x/.zshrc"), ""}, // anchored at home
		{"Read(/secrets/**)", "Read", "/r/secrets/a", "deny"},
		{"Read(/secrets/**)", "Read", "/secrets/a", ""}, // one slash is the repo, not the root
		{"Read(./.env)", "Read", "/r/.env", "deny"},
		{"Read(./.env)", "Read", "/r/sub/.env", ""},
		{"Read(.env)", "Read", "/r/sub/.env", "deny"}, // a bare name, at any depth
		{"Read(*.env)", "Grep", "/r/a/b.env", "deny"},
		{"Read(secrets/**)", "Read", "/r/vendor/secrets/a", "deny"}, // one folder then /**: any depth, in a deny
		{"Read(secrets)", "Read", "/r/secrets/a", "deny"},           // a folder takes what's in it
		{"Read(.env)", "Edit", "/r/.env", "deny"},                   // a Read deny stops edits too
		{"Read(.env)", "NotebookEdit", "/r/.env", ""},               // but not NotebookEdit
		{"Read(src/[ab].go)", "Read", "/r/src/a.go", "deny"},
		{"Read(src/*.go)", "Read", "/r/src/x/a.go", ""}, // * stays in its folder
		{"Edit", "Write", "/anywhere/a", "deny"},        // a bare Edit takes every editing tool
		{"Read", "Glob", "/anywhere", "deny"},
		{"Write", "Edit", "/anywhere/a", ""},
		{"Grep(docs/**)", "Grep", "/r/docs", ""}, // a Grep path rule matches nothing
		{"Edit(!x)", "Edit", "/r/x", ""},
	}
	for _, c := range cases {
		key := "file_path"
		if c.tool == "Grep" || c.tool == "Glob" {
			key = "path"
		}
		if c.tool == "NotebookEdit" {
			key = "notebook_path"
		}
		if got := Decide(rules(nil, []string{c.rule}, nil), c.tool, map[string]any{key: c.path}, "/r"); got != c.want {
			t.Errorf("deny %s, %s %s: Decide = %q, want %q", c.rule, c.tool, c.path, got, c.want)
		}
	}
	// A carve-out from a deny, in the same list.
	s := rules(nil, []string{"Read(*.env)", "Read(!sample.env)"}, nil)
	if got := Decide(s, "Read", map[string]any{"file_path": "/r/a/sample.env"}, "/r"); got != "" {
		t.Errorf("sample.env: Decide = %q, want no decision", got)
	}
	if got := Decide(s, "Read", map[string]any{"file_path": "/r/a/prod.env"}, "/r"); got != "deny" {
		t.Errorf("prod.env: Decide = %q, want deny", got)
	}
}

func TestDecideFollowsSymlinks(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(filepath.Join(repo, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "secret"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret", "key"), []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "secret", "key"), filepath.Join(repo, "src", "key")); err != nil {
		t.Fatal(err)
	}
	// The link is inside src, but what it reads isn't: no allow.
	s := rules([]string{"Read(src/**)"}, nil, nil)
	if got := Decide(s, "Read", map[string]any{"file_path": filepath.Join(repo, "src", "key")}, repo); got != "" {
		t.Errorf("a link out of src: Decide = %q, want no decision", got)
	}
	// A deny on where it leads takes the link.
	s = rules(nil, []string{"Read(//" + filepath.Join(root, "secret") + "/**)"}, nil)
	if got := Decide(s, "Read", map[string]any{"file_path": filepath.Join(repo, "src", "key")}, repo); got != "deny" {
		t.Errorf("a link to a denied file: Decide = %q, want deny", got)
	}
}

func TestDecideIgnoresWhatItDoesntKnow(t *testing.T) {
	for _, s := range [][]byte{
		rules([]string{"WebFetch(domain:example.com)", "mcp__linear__*", "Bash(run_in_background:true)"}, nil, nil),
		[]byte(`{"permissions": {"defaultMode": "plan"}}`),
		[]byte(`{}`),
		nil,
	} {
		if got := Decide(s, "Bash", bash("make"), "/r"); got != "" {
			t.Errorf("%s: Decide = %q, want no decision", s, got)
		}
	}
}

// I1: a Read or Edit deny reaches the files a Bash command names.
func TestDecideAppliesPathRulesToTheFilesABashCommandNames(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "backend")
	if err := os.MkdirAll(filepath.Join(repo, "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "prod.env"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := Permissions{
		Allow: []string{"Bash(cat *)", "Bash(make *)", "Bash(tee *)", "Bash(pnpm --filter @acme/* run jest:*)", "Bash(git *)", "Bash(echo *)"},
		Deny:  []string{"Read(.env)", "Read(*.env)", "Edit(/migrations/**)"},
		Ask:   []string{"Read(secrets/**)"},
	}
	cases := []struct {
		cwd, command, want string
	}{
		{repo, "cat .env", "deny"}, // the reviewer's probe
		{repo, "cat sub/.env", "deny"},
		{root, "cd backend && cat .env", "deny"}, // relative to where cd went
		{repo, "cat *.env", "deny"},              // a glob, as the shell would expand it
		{repo, "make > migrations/1.sql", "deny"},
		{repo, "echo x | tee migrations/1.sql", "deny"},
		{repo, "cat migrations/1.sql", "allow"}, // an Edit rule is for writes
		{repo, "cat secrets/key", "ask"},
		{repo, "cat --file=.env", "deny"},
		{repo, "cat $F", "ask"}, // a word it can't read
		{repo, "cat README.md", "allow"},
		{repo, "pnpm --filter @acme/core run jest x", "allow"},
		{repo, `git commit -m "fix it"`, "allow"},
	}
	for _, c := range cases {
		if got, _ := p.decide("Bash", bash(c.command), c.cwd, repo); got != c.want {
			t.Errorf("%q: decide = %q, want %q", c.command, got, c.want)
		}
	}
}

// I2: parameter rules, in deny and ask.
func TestDecideMatchesParameterRules(t *testing.T) {
	call := func(extra map[string]any) map[string]any {
		m := bash("make x")
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	cases := []struct {
		allow, deny, ask []string
		tool             string
		input            map[string]any
		want             string
	}{
		{[]string{"Bash(make *)"}, []string{"Bash(dangerouslyDisableSandbox:true)"}, nil, "Bash", call(map[string]any{"dangerouslyDisableSandbox": true}), "deny"},
		{[]string{"Bash(make *)"}, []string{"Bash(dangerouslyDisableSandbox:true)"}, nil, "Bash", call(map[string]any{"dangerouslyDisableSandbox": false}), "allow"},
		{[]string{"Bash(make *)"}, []string{"Bash(dangerouslyDisableSandbox:true)"}, nil, "Bash", call(nil), "allow"}, // omitted never matches
		{[]string{"Bash(make *)"}, []string{"Bash(run_in_background : true)"}, nil, "Bash", call(map[string]any{"run_in_background": true}), "deny"},
		{[]string{"Bash(make *)"}, nil, []string{"Bash(run_in_background:true)"}, "Bash", call(map[string]any{"run_in_background": true}), "ask"},
		{[]string{"Bash(make *)"}, []string{"Bash(description:*deploy*)"}, nil, "Bash", call(map[string]any{"description": "deploy it"}), "deny"},
		{[]string{"Bash(make *)"}, []string{"Bash(timeout:*)"}, nil, "Bash", call(map[string]any{"timeout": 5000.0}), "deny"},
		{[]string{"Edit(src/**)"}, []string{"Edit(replace_all:true)"}, nil, "Edit", map[string]any{"file_path": "/r/src/a.go", "replace_all": true}, "deny"},
		{[]string{"Edit(src/**)"}, []string{"Edit(replace_all:true)"}, nil, "Edit", map[string]any{"file_path": "/r/src/a.go"}, "allow"},
		// Rules it can't read: no allow, an ask naming the rule.
		{[]string{"Bash(make *)"}, []string{"Bash(make"}, nil, "Bash", call(nil), "ask"},
		{[]string{"Bash"}, nil, []string{"Bash(make)x"}, "Bash", call(nil), "ask"},
		// Tool-name globs in deny and ask.
		{[]string{"Bash(make *)"}, []string{"*"}, nil, "Bash", call(nil), "deny"},
		{[]string{"Bash(make *)"}, nil, []string{"B*"}, "Bash", call(nil), "ask"},
		{[]string{"Bash(make *)"}, []string{"mcp__*"}, nil, "Bash", call(nil), "allow"},
	}
	for _, c := range cases {
		s := rules(c.allow, c.deny, c.ask)
		if got := Decide(s, c.tool, c.input, "/r"); got != c.want {
			t.Errorf("allow %v deny %v ask %v, %s %v: Decide = %q, want %q", c.allow, c.deny, c.ask, c.tool, c.input, got, c.want)
		}
	}
	p := Permissions{Allow: []string{"Bash(make *)"}, Deny: []string{"Bash(make"}}
	if d, why := p.decide("Bash", bash("make x"), "/r", "/r"); d != "ask" || !strings.Contains(why, "Bash(make") {
		t.Errorf("decide = %q (%q), want ask naming the rule", d, why)
	}
}

// I3: an allow for a wrapper doesn't approve what it wraps.
func TestDecideAWrapperAllowDoesntApproveItsCommand(t *testing.T) {
	cases := []struct{ rule, command, want string }{
		{"Bash(timeout *)", "timeout 5 rm -rf x", ""},
		{"Bash(xargs *)", "xargs rm -rf", ""},
		{"Bash(nohup *)", "nohup rm x", ""},
		{"Bash(timeout 5 make)", "timeout 5 make", "allow"}, // an exact rule still matches as written
	}
	for _, c := range cases {
		if got := Decide(rules([]string{c.rule}, nil, nil), "Bash", bash(c.command), "/r"); got != c.want {
			t.Errorf("allow %s, %q: Decide = %q, want %q", c.rule, c.command, got, c.want)
		}
	}
}

// I4: quotes inside a substitution can't hide a command, and a command
// it can't parse is never allowed past a deny it might match.
func TestDecideSeesThroughQuotesInSubstitutions(t *testing.T) {
	s := rules([]string{"Bash"}, []string{"Bash(rm *)"}, nil)
	cases := map[string]string{
		`echo $(echo ")"; rm x)`:           "deny", // the reviewer's probe
		`echo $(echo ')'; rm x)`:           "deny",
		`echo "$(echo ")"; rm x)"`:         "deny",
		"echo `echo ')'; rm x`":            "deny",
		`echo $(echo "$(echo ")")"; rm x)`: "deny",
		`echo "x; rm y`:                    "ask", // an unclosed quote
		`echo $(rm x`:                      "deny",
		`echo $(echo x`:                    "ask",
		"echo `echo x":                     "ask",
		`echo ")"`:                         "allow",
	}
	for cmd, want := range cases {
		if got := Decide(s, "Bash", bash(cmd), "/r"); got != want {
			t.Errorf("%q: Decide = %q, want %q", cmd, got, want)
		}
	}
	// With no Bash deny or ask, there's nothing to hide from.
	if got := Decide(rules([]string{"Bash"}, nil, nil), "Bash", bash(`echo "x; rm y`), "/r"); got != "allow" {
		t.Errorf("no deny: Decide = %q, want allow", got)
	}
}

// The way Claude commits: a here-doc inside a substitution, whose body
// is text, apostrophes and parentheses included.
func TestDecideReadsAHereDocInsideASubstitutionAsText(t *testing.T) {
	s := rules([]string{"Bash(git commit *)"}, []string{"Bash(rm *)", "Read(.env)"}, nil)
	msg := "git commit -m \"$(cat <<'EOF'\nfix: don't (ever) rm x\n\nCo-Authored-By: C <c@x>\nEOF\n)\""
	if got := Decide(s, "Bash", bash(msg), "/r"); got != "" {
		t.Errorf("Decide = %q, want no decision (complex, but nothing denied or unsure)", got)
	}
	if got := Decide(s, "Bash", bash(msg+" && rm y"), "/r"); got != "deny" {
		t.Errorf("then rm: Decide = %q, want deny", got)
	}
}

// Round 2: every way the reviewer found past a deny. want is "deny",
// "ask", "allow", "" or "deny|ask" (either, but never allow).
type probe struct {
	p        Permissions
	cwd, cmd string
	want     string
}

func runProbes(t *testing.T, repo string, cases []probe) {
	t.Helper()
	for _, c := range cases {
		got, why := c.p.decide("Bash", bash(c.cmd), c.cwd, repo)
		if got != c.want && (c.want != "deny|ask" || got != "deny" && got != "ask") {
			t.Errorf("allow %v deny %v, from %s, %q: decide = %q (%s), want %s", c.p.Allow, c.p.Deny, c.cwd, c.cmd, got, why, c.want)
		}
	}
}

func probeRepo(t *testing.T) (repo, other string) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	repo = filepath.Join(root, "backend")
	if err := os.MkdirAll(filepath.Join(repo, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	other = filepath.Join(root, "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	return repo, other
}

var (
	bareRead  = Permissions{Allow: []string{"Bash"}, Deny: []string{"Read(.env)"}}
	rulesRead = Permissions{Allow: []string{"Bash(cat *)", "Bash(cd *)", "Bash(false)", "Bash(true)", "Bash(echo *)",
		"Bash(xargs *)", "Bash(env *)", "Bash(bash *)", "Bash(head *)"}, Deny: []string{"Read(.env)"}}
	bareRm = Permissions{Allow: []string{"Bash"}, Deny: []string{"Bash(rm *)"}}
)

// 1: a cd may not run, or not last; one it can't follow loses the folder.
func TestDecideChecksWordsInEveryFolderACdCouldLeave(t *testing.T) {
	repo, other := probeRepo(t)
	sub := filepath.Join(repo, "sub")
	anchored := Permissions{Allow: []string{"Bash"}, Deny: []string{"Read(/.env)"}}
	runProbes(t, repo, []probe{
		{rulesRead, repo, "false && cd " + other + "; cat .env", "deny"},
		{rulesRead, repo, "cd " + other + " | true; cat .env", "deny"},
		{rulesRead, repo, "cd " + other + " & cat .env", "deny"},
		{rulesRead, repo, "cd /nonexistent-xyz; cat .env", "deny"},
		{bareRead, repo, "(cd " + other + "); cat .env", "deny"},
		{bareRead, repo, "echo $(cd " + other + "); cat .env", "deny"},
		{anchored, sub, `cd "$(git rev-parse --show-toplevel)" && cat .env`, "ask"},
		{anchored, sub, "cd - && cat .env", "ask"},
		{anchored, sub, "pushd .. && cat .env", "deny"},
		{anchored, sub, "popd && cat .env", "ask"},
		{anchored, sub, "cd $X; cat .env", "ask"},
		{bareRead, repo, "cd .. && cat backend/.env", "deny"},
		{rulesRead, repo, "cd sub && cat x", "allow"},
		{anchored, sub, "cd /abs/path && cat " + filepath.Join(repo, "x"), "allow"}, // absolute words don't depend on the folder
	})
}

// 2: brace expansion.
func TestDecideDoesntTrustBraceWords(t *testing.T) {
	repo, _ := probeRepo(t)
	runProbes(t, repo, []probe{
		{rulesRead, repo, "cat {.env,x}", "deny|ask"},
		{rulesRead, repo, "cat .e{n,}v", "deny|ask"},
		{rulesRead, repo, "cat {a..c}", "deny|ask"},
	})
}

// 3: here-docs: an unquoted body runs its substitutions; a body whose end
// isn't found swallows what follows.
func TestDecideReadsHereDocBodiesAsTheShellDoes(t *testing.T) {
	repo, _ := probeRepo(t)
	runProbes(t, repo, []probe{
		{bareRm, repo, "echo \"$(cat <<EOF\n$(rm x)\nEOF\n)\"", "deny|ask"},
		{bareRm, repo, "cat <<EOF\n$(rm x)\nEOF", "deny|ask"},
		{bareRm, repo, "cat <<EOF\n`rm x`\nEOF", "deny|ask"},
		{bareRm, repo, "cat <<E\"O\"F\nx\nEOF\nrm y", "deny"},
		{bareRm, repo, "cat <<EOF\nx\nrm y", "deny|ask"},     // no end
		{bareRm, repo, "cat <<'EOF'\n$(rm x)\nEOF", "allow"}, // a quoted delimiter: the body is text
		{bareRm, repo, "cat <<\\EOF\n$(rm x)\nEOF", "allow"},
		{bareRm, repo, "cat <<-EOF\n\tx\n\tEOF\nrm y", "deny"},
		{bareRm, repo, "cat <<A <<B\nx\nA\ny\nB\nrm z", "deny"},
	})
}

// 4: the program however it's written, and commands inside strings.
func TestDecideFindsTheProgramHoweverItsWritten(t *testing.T) {
	repo, _ := probeRepo(t)
	runProbes(t, repo, []probe{
		{bareRm, repo, `"rm" -rf x`, "deny"},
		{bareRm, repo, `'rm' -rf x`, "deny"},
		{bareRm, repo, `\rm -rf x`, "deny"},
		{bareRm, repo, `r''m -rf x`, "deny"},
		{bareRm, repo, `$'rm' -rf x`, "deny"},
		{bareRm, repo, `/bin/rm -rf x`, "deny"},
		{bareRm, repo, `bash -c 'rm -rf x'`, "deny"},
		{bareRm, repo, `sh -c "rm -rf x"`, "deny"},
		{bareRm, repo, `bash -lc 'cd /tmp && rm -rf x'`, "deny"},
		{bareRm, repo, `eval "rm -rf x"`, "deny"},
		{bareRm, repo, `exec rm -rf x`, "deny"},
		{bareRm, repo, `env rm -rf x`, "deny"},
		{bareRm, repo, `env -i FOO=1 rm -rf x`, "deny"},
		{bareRm, repo, `bash -c "$CMD"`, "ask"},
		{bareRm, repo, `eval $CMD`, "ask"},
		{bareRm, repo, `source $F`, "ask"},
		{bareRm, repo, `env -S 'rm x'`, "ask"},
		{bareRead, repo, `bash -c 'cat .env'`, "deny"},
		{rulesRead, repo, `bash -c 'cat .env'`, "deny"},
		{rulesRead, repo, `cat .ENV`, "deny"}, // macOS folds case
		{rulesRead, repo, `cat ".e"nv`, "deny"},
		{rulesRead, repo, `cat $'.env'`, "deny"},
		// A wildcard allow can't approve what these run.
		{rulesRead, repo, `bash -c 'echo hi'`, ""},
		{rulesRead, repo, `env X=1 make`, ""},
		{rulesRead, repo, `xargs -n1 make`, ""},
		{rulesRead, repo, `bash script.sh`, "allow"},
	})
}

func TestDecideFoldsCaseForDenies(t *testing.T) {
	s := rules([]string{"Read"}, []string{"Read(.env)", "Edit(/Migrations/**)"}, nil)
	if got := Decide(s, "Read", map[string]any{"file_path": "/r/sub/.ENV"}, "/r"); got != "deny" {
		t.Errorf(".ENV: Decide = %q, want deny", got)
	}
	if got := Decide(s, "Write", map[string]any{"file_path": "/r/migrations/1.sql"}, "/r"); got != "deny" {
		t.Errorf("migrations: Decide = %q, want deny", got)
	}
	// An allow stays exact.
	s = rules([]string{"Edit(src/**)"}, nil, nil)
	if got := Decide(s, "Edit", map[string]any{"file_path": "/r/SRC/a.go"}, "/r"); got != "" {
		t.Errorf("SRC: Decide = %q, want no decision", got)
	}
}

// Round 3, 1: bash reads all its options before the -c string.
func TestDecideFindsTheStringAShellRunsPastItsOptions(t *testing.T) {
	repo, _ := probeRepo(t)
	runProbes(t, repo, []probe{
		{bareRm, repo, `bash -c -e 'rm x'`, "deny"},
		{bareRm, repo, `bash -c -- 'rm x'`, "deny"},
		{bareRm, repo, `bash -c -o pipefail 'rm x'`, "deny"},
		{bareRm, repo, `bash --norc -c 'rm x'`, "deny"},
		{bareRm, repo, `fish -c 'rm x'`, "deny"},
		{bareRm, repo, `/bin/bash -c 'rm x'`, "deny"},
		{bareRm, repo, `"bash" -c 'rm x'`, "deny"},
		{bareRm, repo, `BASH -c 'rm x'`, "deny"},
		{bareRm, repo, `bash -c`, "ask"},
		{bareRm, repo, `bash -c -e`, "ask"},
	})
}

// Round 3, 2: a word it can't resolve in a command a deny or ask rule
// could still take.
func TestDecideDoesntTrustCommandWordsItCantResolve(t *testing.T) {
	repo, _ := probeRepo(t)
	force := Permissions{Allow: []string{"Bash"}, Deny: []string{"Bash(git push --force *)"}}
	runProbes(t, repo, []probe{
		{bareRm, repo, `{rm,-rf,x}`, "ask"},
		{bareRm, repo, `/bin/r? -rf x`, "ask"},
		{bareRm, repo, `/bin/r[m] -rf x`, "ask"},
		{bareRm, repo, `$RM -rf x`, "ask"},
		{bareRm, repo, `"$RM" -rf x`, "ask"},
		{bareRm, repo, `$(echo rm) -rf x`, "ask"},
		{bareRm, repo, `$'r\x6d' -rf x`, "deny"}, // decoded
		{bareRm, repo, `$'r\155' -rf x`, "deny"},
		{bareRm, repo, `$'rm' -rf x`, "deny"},
		{force, repo, `git push --{force,x} origin`, "ask"},
		{force, repo, `git push $F origin`, "ask"},
		// Where the rule's fixed words can't match, nothing to doubt.
		{force, repo, `git add *.go`, "allow"},
		{force, repo, `git commit -m "$(cat <<'EOF'` + "\nx\nEOF\n)\"", "allow"},
		{bareRm, repo, `echo $HOME`, "allow"},
		{bareRm, repo, `ls *.go`, "allow"},
	})
}

// Round 3, 3: shells fed commands on stdin; sudo; the program's case.
func TestDecideSeesCommandsFedToAShell(t *testing.T) {
	repo, _ := probeRepo(t)
	runProbes(t, repo, []probe{
		{bareRm, repo, "bash <<'EOF'\nrm -rf x\nEOF", "deny"},
		{bareRm, repo, "sh <<EOF\nrm -rf x\nEOF", "deny"},
		{bareRm, repo, "sh <<EOF\n$CMD\nEOF", "ask"},
		{bareRm, repo, `sh <<< 'rm -rf x'`, "deny"},
		{bareRm, repo, `bash -s <<< "rm -rf x"`, "deny"},
		{bareRm, repo, `sh <<< "$CMD"`, "ask"},
		{bareRm, repo, `echo 'rm -rf x' | sh`, "ask"},
		{bareRm, repo, `curl x | bash -s`, "ask"},
		{bareRm, repo, `echo 'rm x' | (sh)`, "ask"},
		{bareRm, repo, `echo 'rm x' | { sh; }`, "ask"},
		{bareRm, repo, `echo 'rm x' | if true; then sh; fi`, "ask"},
		{bareRm, repo, `echo 'rm x' | ! sh`, "ask"},
		{bareRm, repo, "echo 'rm x' |\nsh", "ask"},
		{bareRm, repo, "cat <<'A' | sh\nrm x\nA", "deny|ask"},
		{bareRm, repo, "sh <<'A' <<'B'\nls\nA\nrm x\nB", "deny"},
		{bareRm, repo, `echo hi | bash script.sh`, "allow"}, // a script's stdin isn't commands
		{bareRm, repo, "cat <<'EOF'\nrm -rf x\nEOF", "allow"},
		{bareRm, repo, `cat <<< 'rm -rf x'`, "allow"},
		{bareRm, repo, `sudo rm -rf x`, "deny"},
		{bareRm, repo, `sudo -u root -E rm -rf x`, "deny"},
		{bareRm, repo, `doas -u root rm -rf x`, "deny"},
		{bareRm, repo, `sudo --some-new-flag rm x`, "ask"},
		{bareRm, repo, `RM -rf x`, "deny"},
		{bareRm, repo, `/BIN/RM -rf x`, "deny"},
		{Permissions{Allow: []string{"Bash(sudo *)"}}, repo, `sudo make`, ""}, // an allow doesn't reach past sudo
		{Permissions{Allow: []string{"Bash(make *)"}}, repo, `MAKE x`, ""},    // nor folds case
		{bareRm, repo, `echo $((1<<2))`, "allow"},                             // a shift, not a here-doc
	})
}

// Round 4, 1: a shell inside a shell reading stdin, and input built on
// the same line by process substitution.
func TestDecideSeesStdinShellsInsideShells(t *testing.T) {
	repo, _ := probeRepo(t)
	runProbes(t, repo, []probe{
		{bareRm, repo, `echo 'rm x' | bash -c sh`, "ask"},
		{bareRm, repo, `echo 'rm x' | bash -c 'sh -s'`, "ask"},
		{bareRm, repo, `echo 'rm x' | eval sh`, "ask"},
		{bareRm, repo, "bash -c sh <<'EOF'\nrm x\nEOF", "deny"},
		{bareRm, repo, `bash -c sh <<< 'rm x'`, "deny"},
		{bareRead, repo, `echo 'cat .env' | bash -c sh`, "ask"},
		{bareRm, repo, `sh < <(echo 'rm x')`, "deny|ask"},
		{bareRead, repo, `sh < <(echo 'cat .env')`, "ask"},
		{bareRm, repo, `bash <(echo 'rm x')`, "deny|ask"},
		{bareRm, repo, `bash <(curl -s x)`, "ask"},
		// A script file isn't read, here as in Claude Code.
		{bareRm, repo, `bash < x.sh`, "allow"},
		{bareRm, repo, `bash x.sh`, "allow"},
		{bareRm, repo, `bash -c 'bash x.sh' <<< 'ls'`, "allow"},
		{bareRm, repo, `diff <(ls a) <(ls b)`, "allow"},
	})
}

// Round 4, 2 and 3: the other shells; fish's init command.
func TestDecideKnowsMoreShells(t *testing.T) {
	repo, _ := probeRepo(t)
	runProbes(t, repo, []probe{
		{bareRm, repo, `csh -c 'rm x'`, "deny"},
		{bareRm, repo, `tcsh -c 'rm x'`, "deny"},
		{bareRm, repo, `ash -c 'rm x'`, "deny"},
		{bareRm, repo, `mksh -c 'rm x'`, "deny"},
		{bareRm, repo, `yash -c 'rm x'`, "deny"},
		{bareRm, repo, `busybox sh -c 'rm x'`, "deny"},
		{bareRm, repo, `busybox ash -c 'rm x'`, "deny"},
		{bareRm, repo, `/bin/busybox sh -c 'rm x'`, "deny"},
		{bareRm, repo, `echo 'rm x' | csh`, "ask"},
		{bareRm, repo, `echo 'rm x' | busybox sh`, "ask"},
		{bareRm, repo, `fish -C 'rm x'`, "deny"},
		{bareRm, repo, `fish --init-command='rm x'`, "deny"},
		{bareRm, repo, `fish --init-command 'rm x' -c ls`, "deny"},
		{bareRm, repo, `fish -C ls -c 'rm x'`, "deny"},
		{bareRm, repo, `busybox ls`, "allow"},
	})
}

// Round 5: a shell in >(…) reads the command's output, as through a
// pipe; fish takes a long option's unique prefix.
func TestDecideSeesShellsFedByProcessSubstitution(t *testing.T) {
	repo, _ := probeRepo(t)
	runProbes(t, repo, []probe{
		{bareRm, repo, `echo 'rm x' > >(sh)`, "ask"},
		{bareRm, repo, `echo 'rm x' | tee >(bash -s)`, "ask"},
		{bareRm, repo, `tee >(sh) < x`, "ask"},
		{bareRm, repo, "echo 'rm x' >|>(sh)", "ask"},
		{bareRm, repo, "echo 'rm x' >>>(sh)", "ask"},
		{bareRm, repo, "echo hi >|>(cat)", "allow"},
		{bareRm, repo, "cat <<<(rm x)", "deny"},
		{bareRm, repo, `echo hi > >(cat)`, "allow"},
		{bareRm, repo, `diff <(ls a) <(ls b)`, "allow"},
		{bareRm, repo, `fish --init='rm x'`, "deny"},
		{bareRm, repo, `fish --init-com='rm x'`, "deny"},
		{bareRm, repo, `fish --comm 'rm x'`, "deny"},
		{bareRm, repo, `fish --c 'rm x'`, "deny"}, // only --command starts with c
		{bareRm, repo, `fish --debug 'rm x'`, "allow"},
		{bareRm, repo, `fish --d x 'rm x'`, "ask"},   // debug, debug-output, …
		{bareRm, repo, `fish --pro x 'rm x'`, "ask"}, // profile, profile-startup
		{bareRm, repo, `fish --bogus 'rm x'`, "ask"},
		{bareRm, repo, `fish --no-config -c 'rm x'`, "deny"},
		{bareRm, repo, `fish --login x.fish`, "allow"},
	})
}
