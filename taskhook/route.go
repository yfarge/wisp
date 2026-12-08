package taskhook

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// RepoDir is a worktree of the task: its repo's name and its folder.
type RepoDir struct{ Name, Dir string }

// Runner runs one hook command in dir with stdin, within timeout, with
// CLAUDE_PROJECT_DIR set to dir: as `sh -c command` when args is nil (the
// shell form), else command spawned directly with args (the exec form).
type Runner func(command string, args []string, dir string, stdin []byte, timeout time.Duration) (exit int, stdout, stderr []byte)

// Result is what the router answers Claude Code.
type Result struct {
	Exit           int    // 0 or 2
	Stdout, Stderr []byte // Stdout: hookSpecificOutput JSON when there's a decision
	Blocks         []Block
	Log            []string // lines for the router's log: what it couldn't do
}

// Block is one hook that refused a call: by exiting 2, deciding to block,
// or denying it.
type Block struct{ Repo, Hook, Target string }

// DefaultTimeout is a hook's timeout when its settings give none: Claude
// Code's default for command hooks.
const DefaultTimeout = 600 * time.Second

// SettingsFile is where a worktree keeps its Claude Code settings.
const SettingsFile = ".claude/settings.json"

// hookSpec and group are a settings file's hooks:
// {"hooks": {"PreToolUse": [{"matcher": "Edit|Write", "hooks": [{"type": "command", "command": "…", "timeout": 60}]}]}}
type hookSpec struct {
	Type      string   `json:"type"`
	Command   string   `json:"command"`
	Args      []string `json:"args"` // present: the exec form, no shell
	Timeout   float64  `json:"timeout"`
	OnFailure string   `json:"onFailure"` // "block": a failure blocks the call
}

// name is how a hook is named in a block's record: its command line.
func (h hookSpec) name() string {
	if h.Type != "command" && h.Type != "" {
		return h.Type + " hook"
	}
	return strings.Join(append([]string{h.Command}, h.Args...), " ")
}

type group struct {
	Matcher string     `json:"matcher"`
	Hooks   []hookSpec `json:"hooks"`
}

// repoSettings is what the router reads of a worktree's settings.
type repoSettings struct {
	Hooks       map[string][]group `json:"hooks"`
	Permissions Permissions        `json:"permissions"`
}

// Route decides one hook call. repos are the task's worktrees; settings
// reads a worktree's .claude/settings.json.
//
// Only tool events are routed: a repo's hooks for other events (session
// start, prompts, stop) don't carry over. Each repo the call is about has
// its hooks for the event that match tool_name run in its own folder,
// with the original input; on PreToolUse, when no hook blocked, its
// permission rules are applied too (see Decide). A repo whose settings
// can't be read blocks the call: its guardrails can't be checked. Input
// that can't be read lets the call through: a router problem mustn't
// stop all work.
func Route(event string, input []byte, repos []RepoDir, settings func(dir string) ([]byte, error), run Runner) Result {
	if !slices.Contains(ToolEvents, event) {
		return Result{}
	}
	var in map[string]any
	if err := json.Unmarshal(input, &in); err != nil {
		return Result{}
	}
	targets := Targets(in, repos)
	if len(targets) == 0 {
		return Result{}
	}
	tool, _ := in["tool_name"].(string)
	ti, _ := in["tool_input"].(map[string]any)
	cwd, _ := in["cwd"].(string)
	what := target(in)
	pre := event == "PreToolUse"

	var c combined
	var rules []ruleDecision
	for _, repo := range targets {
		s, err := readRepoSettings(settings, repo.Dir)
		if err != nil {
			c.block(repo.Name, SettingsFile, what, fmt.Sprintf("can't read %s: %v", SettingsFile, err))
			if pre {
				return c.result(event)
			}
			continue
		}
		for _, h := range s.hooks(event, tool) {
			if h.Type != "command" && h.Type != "" {
				// Its check can't be made here, so the call can't pass it.
				c.block(repo.Name, h.name(), what, fmt.Sprintf("wisp can't run its %s hook, so it can't check this call; "+
					"move the hook to a command hook or to the task's settings", h.Type))
				c.log = append(c.log, fmt.Sprintf("%s: can't run its %s hook (%s on %s); blocked the call", repo.Name, h.Type, event, tool))
				if pre {
					return c.result(event)
				}
				continue
			}
			timeout := DefaultTimeout
			if h.Timeout > 0 {
				timeout = time.Duration(h.Timeout * float64(time.Second))
			}
			command, args := placeholders(h.Command, repo.Dir), h.Args
			if args != nil {
				args = make([]string, len(h.Args))
				for i, a := range h.Args {
					args[i] = placeholders(a, repo.Dir)
				}
			}
			exit, stdout, stderr := run(command, args, repo.Dir, input, timeout)
			c.add(repo.Name, h, what, exit, stdout, stderr)
			// A blocked call won't run: its other hooks needn't either.
			if pre && len(c.blocked) > 0 {
				return c.result(event)
			}
		}
		if pre {
			d, rule := s.Permissions.decide(tool, ti, cwd, repo.Dir)
			rules = append(rules, ruleDecision{repo.Name, d, rule})
		}
	}
	if pre && len(c.blocked) == 0 {
		c.addRules(rules, len(targets), what)
	}
	return c.result(event)
}

// ruleDecision is what one repo's permission rules said, and by which.
type ruleDecision struct{ repo, decision, rule string }

// readRepoSettings reads and parses a worktree's settings; none (or an
// empty file) is no hooks and no rules.
func readRepoSettings(settings func(dir string) ([]byte, error), dir string) (repoSettings, error) {
	var s repoSettings
	data, err := settings(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return s, nil
	}
	err = json.Unmarshal(data, &s)
	return s, err
}

// hooks are the hooks for event whose matcher takes tool: command hooks
// with a command, and hooks of the other types, which the router can't
// run.
func (s repoSettings) hooks(event, tool string) []hookSpec {
	var out []hookSpec
	for _, g := range s.Hooks[event] {
		if !matches(g.Matcher, tool) {
			continue
		}
		for _, h := range g.Hooks {
			if (h.Type != "command" && h.Type != "") || strings.TrimSpace(h.Command) != "" {
				out = append(out, h)
			}
		}
	}
	return out
}

// placeholders fills in ${CLAUDE_PROJECT_DIR}, as Claude Code does in
// both forms (in the exec form, no shell would).
func placeholders(s, dir string) string {
	return strings.ReplaceAll(s, "${CLAUDE_PROJECT_DIR}", dir)
}

// matches reports whether a hook matcher takes a tool, by Claude Code's
// rules: "" and "*" take every tool; a matcher of only letters, digits,
// _, -, spaces, commas and | is a list of exact names (Edit|Write,
// "Edit, Write"); anything else is an unanchored regular expression
// (Edit.* takes NotebookEdit, ^Notebook any Notebook tool). A matcher
// that isn't a valid expression takes only the tool of that name.
func matches(matcher, tool string) bool {
	if matcher == "" || matcher == "*" {
		return true
	}
	if plainMatcher.MatchString(matcher) {
		for _, name := range strings.FieldsFunc(matcher, func(r rune) bool { return r == '|' || r == ',' }) {
			if strings.TrimSpace(name) == tool {
				return true
			}
		}
		return false
	}
	re, err := regexp.Compile(matcher)
	if err != nil {
		return matcher == tool
	}
	return re.MatchString(tool)
}

var plainMatcher = regexp.MustCompile(`^[A-Za-z0-9_\- ,|]+$`)

// combined gathers the hooks' answers into one.
type combined struct {
	blocked  []string // exit 2 or decision block: "<repo>: <message>"
	errors   []string // other failures, which don't stop the call
	decision string   // the strongest permissionDecision so far
	reasons  []string // the reasons given for that decision
	context  []string
	blocks   []Block
	log      []string
}

var strength = map[string]int{"allow": 1, "ask": 2, "deny": 3}

// block records a refusal: "<repo>: <message>".
func (c *combined) block(repo, hook, target, msg string) {
	c.blocked = append(c.blocked, repo+": "+strings.TrimSpace(msg))
	c.blocks = append(c.blocks, Block{Repo: repo, Hook: hook, Target: target})
}

func (c *combined) add(repo string, h hookSpec, target string, exit int, stdout, stderr []byte) {
	prefixed := func(msg string) string { return repo + ": " + strings.TrimSpace(msg) }
	var out struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
		Specific struct {
			Decision string `json:"permissionDecision"`
			Reason   string `json:"permissionDecisionReason"`
			Context  string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	trimmed := bytes.TrimSpace(stdout)
	// JSON that can't be read is a failure; plain text isn't (Claude Code
	// only shows it in the transcript).
	badJSON := exit == 0 && len(trimmed) > 0 && trimmed[0] == '{' && json.Unmarshal(trimmed, &out) != nil
	if exit == 2 {
		c.block(repo, h.name(), target, string(stderr))
		return
	}
	if exit != 0 || badJSON {
		msg := strings.TrimSpace(string(stderr))
		if h.OnFailure == "block" {
			// As Claude Code does: the failure blocks as exit 2 would.
			why := h.name() + ` failed; blocking because onFailure is "block"`
			if badJSON {
				why = h.name() + ` printed JSON that can't be read; blocking because onFailure is "block"`
			}
			if msg != "" {
				why += ": " + msg
			}
			c.block(repo, h.name(), target, why)
			return
		}
		if msg != "" {
			c.errors = append(c.errors, prefixed(msg))
		}
		return
	}
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return
	}
	if out.Decision == "block" {
		// The same as exiting 2 with the reason on stderr, on either event.
		c.block(repo, h.name(), target, out.Reason)
		return
	}
	if ctx := strings.TrimSpace(out.Specific.Context); ctx != "" {
		c.context = append(c.context, ctx)
	}
	d, reason := out.Specific.Decision, out.Specific.Reason
	if d == "" && out.Decision == "approve" { // the older form
		d, reason = "allow", out.Reason
	}
	if strength[d] == 0 {
		return
	}
	if d == "deny" {
		c.blocks = append(c.blocks, Block{Repo: repo, Hook: h.name(), Target: target})
	}
	c.decide(d, prefixed(reason))
}

// decide merges one decision in: the strongest stands, with the reasons
// given for it.
func (c *combined) decide(d, reason string) {
	switch {
	case strength[d] > strength[c.decision]:
		c.decision, c.reasons = d, nil
	case strength[d] < strength[c.decision]:
		return
	}
	if _, r, _ := strings.Cut(reason, ": "); strings.TrimSpace(r) != "" {
		c.reasons = append(c.reasons, reason)
	}
}

// addRules merges the target repos' permission rules: any deny denies
// (a block), else any ask asks, else the call is allowed only when every
// target repo allows it. They combine with the hooks' decision the same
// way: deny over ask over allow.
func (c *combined) addRules(rules []ruleDecision, targets int, target string) {
	count := map[string]int{}
	for _, r := range rules {
		count[r.decision]++
	}
	var want string
	switch {
	case count["deny"] > 0:
		want = "deny"
	case count["ask"] > 0:
		want = "ask"
	case count["allow"] == targets:
		want = "allow"
	default:
		return
	}
	for _, r := range rules {
		if r.decision != want {
			continue
		}
		if want == "deny" {
			c.blocks = append(c.blocks, Block{Repo: r.repo, Hook: r.rule, Target: target})
		}
		c.decide(want, r.repo+": "+r.rule)
	}
}

func (c *combined) result(event string) Result {
	if len(c.blocked) > 0 {
		return Result{Exit: 2, Stderr: []byte(strings.Join(c.blocked, "\n")), Blocks: c.blocks, Log: c.log}
	}
	res := Result{Blocks: c.blocks, Log: c.log}
	if len(c.errors) > 0 {
		res.Stderr = []byte(strings.Join(c.errors, "\n"))
	}
	specific := map[string]any{"hookEventName": event}
	if c.decision != "" && event == "PreToolUse" {
		specific["permissionDecision"] = c.decision
		if len(c.reasons) > 0 {
			specific["permissionDecisionReason"] = strings.Join(c.reasons, "\n")
		}
	}
	if len(c.context) > 0 {
		specific["additionalContext"] = strings.Join(c.context, "\n")
	}
	if len(specific) > 1 {
		res.Stdout, _ = json.Marshal(map[string]any{"hookSpecificOutput": specific})
	}
	return res
}

// target is what a call works on, for a block's record: the file or
// folder, else the command.
func target(in map[string]any) string {
	ti, _ := in["tool_input"].(map[string]any)
	for _, k := range []string{"file_path", "notebook_path", "path", "command"} {
		if s, _ := ti[k].(string); s != "" {
			return s
		}
	}
	cwd, _ := in["cwd"].(string)
	return cwd
}

// MayTarget reports whether a call could be about a repo at all, from the
// call alone: a tool event, for a file tool or Bash. The router answers
// the rest without looking up the task.
func MayTarget(event string, input []byte) bool {
	if !slices.Contains(ToolEvents, event) {
		return false
	}
	var in struct {
		Tool string `json:"tool_name"`
	}
	if json.Unmarshal(input, &in) != nil {
		return false
	}
	return in.Tool == "Bash" || pathTools[in.Tool] != ""
}

// pathTools are the file tools and the key of the path each works on.
var pathTools = map[string]string{
	"Read": "file_path", "Write": "file_path", "Edit": "file_path", "MultiEdit": "file_path",
	"NotebookEdit": "notebook_path", "NotebookRead": "notebook_path",
	"Glob": "path", "Grep": "path", "LS": "path",
}

// Targets says which repos a call is about:
//   - a file tool: the repo whose folder holds its path (Glob and Grep
//     search cwd when given none);
//   - Bash: the repo whose folder holds cwd, and the repos the command
//     names as a path, from cwd or after a cd (../backend/run.sh,
//     cd ../backend, an absolute path into one); from the task folder,
//     also any word starting with a repo's folder (backend/…, ./backend,
//     git -C backend, cd frontend). A path into a repo's main checkout
//     names none;
//   - anything else (MCP, web, subagents), or no match: none.
//
// Paths are compared with symlinks resolved on both sides, so a task
// reached through a link is still found; a path that doesn't exist yet
// (a Write's new file) is judged by its deepest folder that does.
func Targets(input map[string]any, repos []RepoDir) []RepoDir {
	tool, _ := input["tool_name"].(string)
	ti, _ := input["tool_input"].(map[string]any)
	cwd, _ := input["cwd"].(string)
	if tool != "Bash" && pathTools[tool] == "" {
		return nil
	}
	dirs := make([]string, len(repos))
	for i, r := range repos {
		dirs[i] = realPath(r.Dir)
	}
	holding := func(p string) []RepoDir {
		if !filepath.IsAbs(p) {
			if cwd == "" {
				return nil
			}
			p = filepath.Join(cwd, p)
		}
		p = realPath(p)
		best := -1
		for i, d := range dirs {
			if within(p, d) && (best < 0 || len(d) > len(dirs[best])) {
				best = i
			}
		}
		if best < 0 {
			return nil
		}
		return []RepoDir{repos[best]}
	}

	if key := pathTools[tool]; key != "" {
		p, _ := ti[key].(string)
		if p == "" && (tool == "Glob" || tool == "Grep" || tool == "LS") {
			p = cwd
		}
		if p == "" {
			return nil
		}
		return holding(p)
	}

	// Bash.
	if cwd == "" {
		return nil
	}
	command, _ := ti["command"].(string)
	named := map[int]bool{}
	// The repos it names as a path, from cwd or after a cd: a command run
	// in one repo may work in another.
	nameRepos := func() {
		for _, p := range namedPaths(command, cwd) {
			for _, r := range holding(p) {
				named[slices.Index(repos, r)] = true
			}
		}
	}
	if in := holding(cwd); in != nil {
		nameRepos()
		out := in
		for i, r := range repos {
			if named[i] && r != in[0] {
				out = append(out, r)
			}
		}
		return out
	}
	here := realPath(cwd)
	inTaskFolder := false
	for _, d := range dirs {
		if filepath.Dir(d) == here {
			inTaskFolder = true
		}
	}
	if !inTaskFolder {
		return nil
	}
	nameRepos()
	for _, w := range words(command) {
		if _, v, ok := strings.Cut(w, "="); ok && strings.HasPrefix(w, "-") {
			w = v // --file=backend/a
		}
		if filepath.IsAbs(w) {
			for _, r := range holding(w) {
				named[slices.Index(repos, r)] = true
			}
			continue
		}
		for strings.HasPrefix(w, "./") {
			w = strings.TrimLeft(w[2:], "/")
		}
		first, _, _ := strings.Cut(w, "/")
		for i, d := range dirs {
			if first != "" && first == filepath.Base(d) {
				named[i] = true
			}
		}
	}
	var out []RepoDir
	for i, r := range repos {
		if named[i] {
			out = append(out, r)
		}
	}
	return out
}

// words splits a shell command into its words, roughly: at spaces and at
// ; & | ( ) < > and backquotes, with quotes and backslashes taken out. It
// doesn't expand anything; it's enough to see which folders a command
// names.
func words(command string) []string {
	var out []string
	var cur strings.Builder
	inWord := false
	flush := func() {
		if inWord {
			out = append(out, cur.String())
		}
		cur.Reset()
		inWord = false
	}
	for i := 0; i < len(command); i++ {
		ch := command[i]
		switch {
		case ch == '\'':
			inWord = true
			j := strings.IndexByte(command[i+1:], '\'')
			if j < 0 {
				j = len(command) - i - 1
			}
			cur.WriteString(command[i+1 : i+1+j])
			i += j + 1
		case ch == '"':
			inWord = true
			for i++; i < len(command) && command[i] != '"'; i++ {
				if command[i] == '\\' && i+1 < len(command) {
					i++
				}
				cur.WriteByte(command[i])
			}
		case ch == '\\' && i+1 < len(command):
			inWord = true
			i++
			cur.WriteByte(command[i])
		case strings.IndexByte(" \t\n;&|()<>`", ch) >= 0:
			flush()
		default:
			inWord = true
			cur.WriteByte(ch)
		}
	}
	flush()
	return out
}

// within reports whether p is dir or inside it.
func within(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir+string(filepath.Separator))
}

// realPath is p with symlinks resolved, as far as it exists: a path that
// doesn't exist yet is judged by the deepest folder above it that does.
func realPath(p string) string {
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	parent := filepath.Dir(p)
	if parent == p {
		return p
	}
	return filepath.Join(realPath(parent), filepath.Base(p))
}

// ReadSettings reads a worktree's settings file. A worktree without one
// has no hooks to run.
func ReadSettings(dir string) ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(dir, SettingsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}
