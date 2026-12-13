package taskhook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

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

// SettingsFile is where a worktree keeps its Claude Code settings. It is
// permissions.SettingsFile, pinned equal by a test in command.
const SettingsFile = ".claude/settings.json"

// Answer is what was decided of one call before it is run: each repo the
// call is about, in order (wispd's answer to the router).
type Answer struct {
	Repos []Repo
}

// Repo is one repo the call is about: its hooks for the call's event that
// take its tool, as its settings file writes them (a JSON array); why its
// settings couldn't be read, when they couldn't; and, on PreToolUse, what
// its permission rules decided ("deny", "ask", "allow" or "") and by
// which rule.
type Repo struct {
	Name, Dir      string
	Hooks          json.RawMessage
	Error          string
	Decision, Rule string
}

// hookSpec is one hook of a repo's, as its settings write it.
type hookSpec struct {
	Type      string   `json:"type"`
	Command   string   `json:"command"`
	Args      []string `json:"args"` // present: the exec form, no shell
	Timeout   float64  `json:"timeout"`
	OnFailure string   `json:"onFailure"` // "block": a failure blocks the call
}

// HookSpec is hookSpec, by a name a test in command can reach: it pins
// the shape to permissions.HookSpec, by which wispd reads a settings
// file's hooks and refuses one whose hooks don't fit.
type HookSpec = hookSpec

// name is how a hook is named in a block's record: its command line.
func (h hookSpec) name() string {
	if h.Type != "command" && h.Type != "" {
		return h.Type + " hook"
	}
	return strings.Join(append([]string{h.Command}, h.Args...), " ")
}

// Run runs one call's answer. Each repo has its hooks run in its own
// folder, in order, with the call's own input; on PreToolUse, when no hook
// blocked, the repos' permission rules apply too, combined with the
// hooks' decisions. A repo whose settings couldn't be read blocks the
// call: its guardrails can't be checked. A hook of a type the router
// can't run blocks too. On PreToolUse the first block stops the call: the
// rest needn't run. Input that can't be read lets the call through: a
// router problem mustn't stop all work.
func Run(event string, a Answer, input []byte, run Runner) Result {
	if len(a.Repos) == 0 {
		return Result{}
	}
	var in map[string]any
	if err := json.Unmarshal(input, &in); err != nil {
		return Result{}
	}
	tool, _ := in["tool_name"].(string)
	what := target(in)
	pre := event == "PreToolUse"

	var c combined
	var rules []ruleDecision
	for _, repo := range a.Repos {
		hooks, err := repo.hooks()
		if err != nil {
			c.block(repo.Name, SettingsFile, what, err.Error())
			if pre {
				return c.result(event)
			}
			continue
		}
		for _, h := range hooks {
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
			rules = append(rules, ruleDecision{repo.Name, repo.Decision, repo.Rule})
		}
	}
	if pre && len(c.blocked) == 0 {
		c.addRules(rules, len(a.Repos), what)
	}
	return c.result(event)
}

// hooks reads the repo's hooks, or says why it can't be checked: its
// settings couldn't be read, or its hooks as given can't be.
func (r Repo) hooks() ([]hookSpec, error) {
	if r.Error != "" {
		return nil, fmt.Errorf("can't read %s: %s", SettingsFile, r.Error)
	}
	var hooks []hookSpec
	if len(bytes.TrimSpace(r.Hooks)) == 0 {
		return nil, nil
	}
	if err := json.Unmarshal(r.Hooks, &hooks); err != nil {
		return nil, fmt.Errorf("can't read its hooks from %s: %v", SettingsFile, err)
	}
	return hooks, nil
}

// ruleDecision is what one repo's permission rules said, and by which.
type ruleDecision struct{ repo, decision, rule string }

// placeholders fills in ${CLAUDE_PROJECT_DIR}, as Claude Code does in
// both forms (in the exec form, no shell would).
func placeholders(s, dir string) string {
	return strings.ReplaceAll(s, "${CLAUDE_PROJECT_DIR}", dir)
}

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
