package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"wisp/apps/cli/skill"
	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/common/shellquote"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/gateway/claude"
	"wisp/lib/gateway/process"
	"wisp/lib/wire"
)

// claudeHooks are the Claude Code events wisp listens to, with their matchers.
var claudeHooks = []struct{ event, matcher string }{
	{"SessionStart", ""},
	{"UserPromptSubmit", ""},
	{"PreToolUse", "AskUserQuestion"},
	{"PermissionRequest", ""},
	{"PostToolUse", ""},
	{"PostToolUseFailure", ""},
	{"Notification", ""},
	{"Stop", ""},
	{"StopFailure", ""},
	{"SessionEnd", ""},
	{"CwdChanged", ""},
}

// ourHook marks the hook commands wisp installed.
const ourHook = " hook claude "

const installHooksUsage = "usage: wisp install-hooks [--remove]"

// RunInstallHooks handles `wisp install-hooks [--remove]`: it adds wisp's
// status hooks to Claude Code's user settings, or takes them out. Without
// --remove it also installs or updates wispd's launch agent.
func RunInstallHooks(args []string) error {
	return runInstallHooks(args, client.DefaultReach)
}

// runInstallHooks is RunInstallHooks reaching wispd as reachFn says.
func runInstallHooks(args []string, reachFn func() (client.Reach, error)) error {
	remove := false
	for _, a := range args {
		if a != "--remove" {
			return errs.UsageText(installHooksUsage)
		}
		remove = true
	}
	if err := policycheck.CheckActor(caller(), "hooks", "install", policycheck.Facts{}); err != nil {
		return err
	}
	path, err := claudeSettingsPath()
	if err != nil {
		return err
	}
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	updated, err := installHooks(old, process.Self(), remove)
	if err != nil {
		return errs.New(errs.Internal, "%s: %w", path, err)
	}
	// What happened to the skill, said after the settings' lines.
	skillLine := ""
	if dir, err := claudeConfigDir(); err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: skipping the skill: %v\n", err)
	} else if remove {
		if removed, err := removeSkill(dir); err != nil {
			fmt.Fprintf(os.Stderr, "wisp: warning: removing the skill: %v\n", err)
		} else if removed {
			skillLine = "wisp: removed the skill from " + skillPath(dir)
		}
	} else if did, err := installSkill(dir); err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: installing the skill: %v\n", err)
	} else if did != "" {
		skillLine = "wisp: " + did + " the skill in " + skillPath(dir)
	}
	// Trusting the tasks folder lets a new task's agent start without
	// Claude Code's trust prompt. --remove leaves the trust alone: you
	// may well have given it yourself. The tasks folder is the one
	// wispd's config names: when wispd already answers, it is read here,
	// as the CLI read config.toml itself; when it doesn't, once
	// installDaemon has it answering (Decision 22).
	trustLine, trustLater := "", false
	var r client.Reach
	var reachErr error
	if !remove {
		if r, reachErr = reachFn(); reachErr == nil {
			trustLine, trustLater = trustEarly(context.Background(), r)
		}
	}
	// The skill and trust lines are said only when the command succeeds.
	sayRest := func() error {
		if skillLine != "" {
			fmt.Println(skillLine)
		}
		if trustLine != "" {
			fmt.Println(trustLine)
		}
		if remove {
			return nil // wispd stays installed
		}
		// Before the tasks are read, which needs wispd. When it can't be
		// installed, the hooks stay written.
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		if reachErr != nil {
			return errs.New(errs.Internal, "%w", reachErr)
		}
		if err := installDaemon(ctx, r, os.Stdout, os.Stderr); err != nil {
			return err
		}
		if trustLater {
			if line := trustTasksFolder(ctx, wispdClient(r)); line != "" {
				fmt.Println(line)
			}
		}
		// Tasks made before wisp linked their repos' skills get them.
		linkEveryTaskSkills(ctx, r)
		return nil
	}
	if bytes.Equal(old, updated) {
		fmt.Printf("wisp: %s already up to date\n", path)
		return sayRest()
	}
	if len(old) > 0 {
		if err := os.WriteFile(path+".wisp-bak", old, 0o600); err != nil {
			return errs.New(errs.Internal, "backing up %s: %w", path, err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".wisp-tmp"
	if err := os.WriteFile(tmp, updated, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if remove {
		fmt.Printf("wisp: removed the status hooks from %s\n", path)
	} else {
		fmt.Printf("wisp: installed the status hooks in %s\n", path)
	}
	if len(old) > 0 {
		fmt.Printf("wisp: the previous file is kept in %s.wisp-bak\n", path)
	}
	return sayRest()
}

// wispdClient is a cli client of r's wispd, which may not answer.
func wispdClient(r client.Reach) *client.Client {
	return client.New(r.Paths.Socket, client.WithKind("cli"))
}

// trustEarly is trustTasksFolder, when r's wispd already answers and
// gives its config within client.ProbeBudget: the line to say, and later
// false. Otherwise it says nothing, and later is true: install-hooks
// trusts once installDaemon has a wispd of this build answering. A miss
// here only puts the trust off, so it waits no longer than a probe.
func trustEarly(ctx context.Context, r client.Reach) (line string, later bool) {
	c := wispdClient(r)
	if !c.Up(ctx, client.ProbeBudget) {
		return "", true
	}
	rep, err := c.Config(ctx, client.ProbeBudget)
	if err != nil {
		return "", true // as from a wispd of a build without GET /v1/config
	}
	return trustReported(rep), false
}

// trustTasksFolder asks c's wispd for config.toml as it reads now (GET
// /v1/config) and trusts the tasks folder it names (trustReported). A
// read that fails is a warning.
func trustTasksFolder(ctx context.Context, c *client.Client) string {
	rep, err := c.Config(ctx, client.ReadBudget)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: not trusting the tasks folder: %v\n", client.FromWire(err))
		return ""
	}
	return trustReported(rep)
}

// trustReported says rep's warnings on stderr, a line each, then has
// Claude Code trust rep's tasks folder (claude.TrustTasksFolder). It
// gives the line to say when that changed anything; a config that
// doesn't decode, or a trust that fails, is a warning.
func trustReported(rep wire.ConfigReport) string {
	for _, line := range rep.Warnings {
		fmt.Fprintln(os.Stderr, line)
	}
	if rep.Error != "" {
		fmt.Fprintf(os.Stderr, "wisp: warning: not trusting the tasks folder: %s\n", rep.Error)
		return ""
	}
	did, err := claude.TrustTasksFolder(rep.TasksDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: trusting %s for Claude Code: %v\n", rep.TasksDir, err)
		return ""
	}
	if !did {
		return ""
	}
	return "wisp: Claude Code now trusts " + rep.TasksDir + ", so new tasks' agents start without the trust prompt"
}

// claudeConfigDir is Claude Code's user config folder: CLAUDE_CONFIG_DIR, or
// ~/.claude. Its settings and skills both live there.
func claudeConfigDir() (string, error) {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude"), nil
}

func claudeSettingsPath() (string, error) {
	dir, err := claudeConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "settings.json"), nil
}

// installHooks returns settings with wisp's hooks in (or out, with remove).
// Other hooks and settings stay, and so does the order of top-level keys.
func installHooks(settings []byte, exePath string, remove bool) ([]byte, error) {
	keys, values, err := orderedObject(settings)
	if err != nil {
		return nil, err
	}
	hooks := map[string][]map[string]any{}
	if raw, ok := values["hooks"]; ok {
		if err := json.Unmarshal(raw, &hooks); err != nil {
			return nil, fmt.Errorf("hooks: %w", err)
		}
	}

	// Take ours out wherever they are.
	for event, groups := range hooks {
		var kept []map[string]any
		for _, g := range groups {
			list, _ := g["hooks"].([]any)
			var rest []any
			for _, h := range list {
				if m, ok := h.(map[string]any); ok {
					if c, _ := m["command"].(string); strings.Contains(c, ourHook) {
						continue
					}
				}
				rest = append(rest, h)
			}
			if len(rest) > 0 {
				g["hooks"] = rest
				kept = append(kept, g)
			}
		}
		if len(kept) > 0 {
			hooks[event] = kept
		} else {
			delete(hooks, event)
		}
	}

	if !remove {
		for _, h := range claudeHooks {
			g := map[string]any{"hooks": []any{map[string]any{
				"type":    "command",
				"command": shellquote.Quote(exePath) + ourHook + h.event,
				"timeout": 10,
			}}}
			if h.matcher != "" {
				g["matcher"] = h.matcher
			}
			hooks[h.event] = append(hooks[h.event], g)
		}
	}

	if len(hooks) == 0 {
		delete(values, "hooks")
	} else {
		raw, err := json.Marshal(hooks)
		if err != nil {
			return nil, err
		}
		if _, ok := values["hooks"]; !ok {
			keys = append(keys, "hooks")
		}
		values["hooks"] = raw
	}

	var compact bytes.Buffer
	compact.WriteByte('{')
	first := true
	for _, k := range keys {
		v, ok := values[k]
		if !ok {
			continue
		}
		if !first {
			compact.WriteByte(',')
		}
		first = false
		kb, _ := json.Marshal(k)
		compact.Write(kb)
		compact.WriteByte(':')
		if err := json.Compact(&compact, v); err != nil {
			return nil, err
		}
	}
	compact.WriteByte('}')
	var out bytes.Buffer
	if err := json.Indent(&out, compact.Bytes(), "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// orderedObject reads a JSON object's keys in order and their raw values.
func orderedObject(data []byte) ([]string, map[string]json.RawMessage, error) {
	values := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, values, nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, nil, fmt.Errorf("not a JSON object")
	}
	var keys []string
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, nil, err
		}
		k, _ := t.(string)
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, nil, err
		}
		if _, dup := values[k]; !dup {
			keys = append(keys, k)
		}
		values[k] = raw
	}
	return keys, values, nil
}

func skillPath(configDir string) string {
	return filepath.Join(configDir, "skills", "wisp", "SKILL.md")
}

// isOurSkill reports whether a skill file's closed frontmatter (between
// "---" lines) says wisp manages it.
func isOurSkill(data []byte) bool {
	lines := strings.Split(string(data), "\n")
	if len(lines) == 0 || lines[0] != "---" {
		return false
	}
	for _, line := range lines[1:] {
		if line == "---" {
			return false // closed without the marker
		}
		if strings.TrimSpace(line) == "managed-by: wisp" {
			return closed(lines)
		}
	}
	return false
}

// closed reports whether the frontmatter has a closing "---" line.
func closed(lines []string) bool {
	for _, l := range lines[1:] {
		if l == "---" {
			return true
		}
	}
	return false
}

// installSkill writes the wisp skill for agents to the Claude config folder's skills/wisp,
// when it's absent or wisp's own; a skill someone else wrote stays, with a
// warning. did is what it did: "installed", "updated", or "" for nothing.
func installSkill(configDir string) (did string, err error) {
	path := skillPath(configDir)
	old, err := os.ReadFile(path)
	switch {
	case err == nil && !isOurSkill(old):
		fmt.Fprintf(os.Stderr, "wisp: warning: %s isn't wisp's (no managed-by: wisp); left as it is\n", path)
		return "", nil
	case err == nil && bytes.Equal(old, skill.Text):
		return "", nil
	case err == nil:
		did = "updated"
	case os.IsNotExist(err):
		did = "installed"
	default:
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, skill.Text, 0o644); err != nil {
		return "", err
	}
	return did, nil
}

// removeSkill takes out the skill wisp installed, and only that one;
// removed says whether there was one.
func removeSkill(configDir string) (removed bool, err error) {
	path := skillPath(configDir)
	old, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !isOurSkill(old) {
		return false, nil
	}
	if err := os.Remove(path); err != nil {
		return false, err
	}
	os.Remove(filepath.Dir(path)) // only if empty
	return true, nil
}
