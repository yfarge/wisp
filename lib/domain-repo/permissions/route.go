package permissions

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// ToolEvents are the events the hook router is registered for: the ones
// about a tool call, which can be routed to a repo. taskhook keeps a copy,
// pinned equal by a test in command.
var ToolEvents = []string{"PreToolUse", "PostToolUse"}

// SettingsFile is where a worktree keeps its Claude Code settings.
const SettingsFile = ".claude/settings.json"

// RepoDir is a worktree of the task: its repo's name and its folder.
type RepoDir struct{ Name, Dir string }

// Repo is what one repo the call is about says of it: its hooks for the
// event whose matcher takes the call's tool, as its settings file writes
// them (a JSON array, nil for none); why its settings can't be read, when
// they can't; and, on PreToolUse, what its permission rules decided
// ("deny", "ask", "allow" or "") and the rule that did.
type Repo struct {
	RepoDir
	Hooks          json.RawMessage
	Error          string
	Decision, Rule string
}

// Route decides one tool call for the hook router: which of the task's
// worktrees it is about (Targets), and for each, its matching hooks, its
// settings' error, and on PreToolUse its rules' decision (Decide). input
// is the call's tool_name, tool_input and cwd; settings reads a
// worktree's settings file (ReadSettings). Only tool events are routed: a
// repo's hooks for other events (session start, prompts, stop) don't
// carry over. Input that can't be read is about no repo.
//
// It runs nothing: the router runs the hooks, in their repo, and combines
// their answers with the rules' (taskhook.Run).
func Route(event string, input []byte, repos []RepoDir, settings func(dir string) ([]byte, error)) []Repo {
	if !slices.Contains(ToolEvents, event) {
		return nil
	}
	var in map[string]any
	if err := json.Unmarshal(input, &in); err != nil {
		return nil
	}
	tool, _ := in["tool_name"].(string)
	ti, _ := in["tool_input"].(map[string]any)
	cwd, _ := in["cwd"].(string)
	var out []Repo
	for _, dir := range Targets(in, repos) {
		r := Repo{RepoDir: dir}
		s, raw, err := readRepoSettings(settings, dir.Dir)
		if err != nil {
			r.Error = err.Error()
			out = append(out, r)
			continue
		}
		if hooks := s.hooks(event, tool, raw); len(hooks) > 0 {
			r.Hooks, _ = json.Marshal(hooks) // raw JSON: marshalling can't fail
		}
		if event == "PreToolUse" {
			r.Decision, r.Rule = s.Permissions.decide(tool, ti, cwd, dir.Dir)
		}
		out = append(out, r)
	}
	return out
}

// hookSpec and group are a settings file's hooks:
// {"hooks": {"PreToolUse": [{"matcher": "Edit|Write", "hooks": [{"type": "command", "command": "…", "timeout": 60}]}]}}
// Their names are in the errors a settings file that can't be read gives.
type hookSpec struct {
	Type      string   `json:"type"`
	Command   string   `json:"command"`
	Args      []string `json:"args"`
	Timeout   float64  `json:"timeout"`
	OnFailure string   `json:"onFailure"`
}

// HookSpec is hookSpec, by a name a test in command can reach: it pins
// the shape to taskhook.HookSpec, by which the router runs the hooks. An
// alias, so the errors still name hookSpec.
type HookSpec = hookSpec

type group struct {
	Matcher string     `json:"matcher"`
	Hooks   []hookSpec `json:"hooks"`
}

// repoSettings is what the router reads of a worktree's settings.
type repoSettings struct {
	Hooks       map[string][]group `json:"hooks"`
	Permissions Permissions        `json:"permissions"`
}

// rawHooks is a settings file's hooks as it writes them.
type rawHooks struct {
	Hooks map[string][]struct {
		Hooks []json.RawMessage `json:"hooks"`
	} `json:"hooks"`
}

// readRepoSettings reads and parses a worktree's settings, and its hooks
// as written; none (or an empty file) is no hooks and no rules.
func readRepoSettings(settings func(dir string) ([]byte, error), dir string) (repoSettings, rawHooks, error) {
	var s repoSettings
	var raw rawHooks
	data, err := settings(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return s, raw, nil
	}
	if err != nil {
		return s, raw, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return s, raw, nil
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, raw, asTaskhooks(err)
	}
	err = json.Unmarshal(data, &raw) // the same arrays, so it reads as s did
	return s, raw, err
}

// asTaskhooks keeps a type error's text as the router gave it while these
// types were taskhook's: the text is what a blocked call tells Claude, and
// Go names the type in it with its package (of type []permissions.group).
func asTaskhooks(err error) error {
	var te *json.UnmarshalTypeError
	if !errors.As(err, &te) || te.Type == nil {
		return err
	}
	ours := " of type " + te.Type.String()
	msg := err.Error()
	if !strings.HasSuffix(msg, ours) {
		return err
	}
	return errors.New(strings.TrimSuffix(msg, ours) + " of type " + strings.ReplaceAll(te.Type.String(), "permissions.", "taskhook."))
}

// hooks are the hooks for event whose matcher takes tool, as written:
// command hooks with a command, and hooks of the other types, which the
// router can't run, and blocks on.
func (s repoSettings) hooks(event, tool string, raw rawHooks) []json.RawMessage {
	var out []json.RawMessage
	for i, g := range s.Hooks[event] {
		if !matches(g.Matcher, tool) {
			continue
		}
		for j, h := range g.Hooks {
			if (h.Type != "command" && h.Type != "") || strings.TrimSpace(h.Command) != "" {
				out = append(out, raw.Hooks[event][i].Hooks[j])
			}
		}
	}
	return out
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

// MayTarget reports whether a call could be about a repo at all, from the
// call alone: a tool event, for a file tool or Bash. The router answers
// the rest without asking which task the call is in.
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
