package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/common/shellquote"
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/gateway/process"
)

// completeCommands are the commands Tab offers; internal ones are left out.
var completeCommands = []string{"about", "add", "agent", "archive", "completion", "daemon", "db", "doctor", "done", "explain", "import", "info", "install-hooks",
	"jump", "list", "pane", "pick", "prune", "remove", "rename", "resume", "setup", "tmux-init", "workflow"}

// nameArg is the argument, counted from 1, that takes a task, or a
// <task>/<repo>.
var nameArg = map[string]int{"about": 1, "archive": 1, "done": 1, "explain": 1, "info": 1, "remove": 1, "rename": 1, "resume": 1, "setup": 1}

var completeFlags = map[string][]string{
	"about":         {"--clear"},
	"add":           {"--about", "--no-attach", "--repos"},
	"daemon":        {"--dry-run", "-f", "-n"},
	"done":          {"--clear"},
	"import":        {"--dry-run"},
	"install-hooks": {"--remove"},
	"list":          {"--all", "--json"},
	"prune":         {"--older-than", "--yes"},
	"remove":        {"--delete-branch", "--force"},
	"rename":        {"--branch"},
	"resume":        {"--all", "--no-attach"},
	"workflow":      {"--abandon", "--all"},
}

// subcommands are the words a command takes as its first argument.
var subcommands = map[string][]string{
	"agent":      {"claude"},
	"completion": {"bash", "zsh"},
	"daemon":     {"install", "logs", "status", "uninstall"},
	"db":         {"restore"},
	"pane":       {"set-resume", "status"},
	"workflow":   {"cancel", "list", "resume", "show"},
}

// complete gives what Tab offers for a command line typed so far.
func complete(line string, names []string) []string {
	words := strings.Fields(line)
	if len(words) == 0 {
		return nil
	}
	if strings.HasSuffix(line, " ") {
		words = append(words, "")
	}
	partial := words[len(words)-1]
	var before []string // the words between the program and the partial one, without -v
	for _, w := range words[1 : len(words)-1] {
		if w != "-v" {
			before = append(before, w)
		}
	}
	if len(before) == 0 {
		return withPrefix(completeCommands, partial)
	}
	cmd := before[0]
	if strings.HasPrefix(partial, "-") {
		return withPrefix(completeFlags[cmd], partial)
	}
	pos := 1
	for _, w := range before[1:] {
		if !strings.HasPrefix(w, "-") {
			pos++
		}
	}
	if nameArg[cmd] == pos {
		return withPrefix(names, partial)
	}
	if pos == 1 {
		return withPrefix(subcommands[cmd], partial)
	}
	return nil
}

func withPrefix(all []string, prefix string) []string {
	var out []string
	for _, s := range all {
		if strings.HasPrefix(s, prefix) {
			out = append(out, s)
		}
	}
	return out
}

// completionScript is what `wisp completion <shell>` prints for the shell
// to eval: Tab runs wisp itself, with COMP_LINE set, for both wisp and ws.
func completionScript(shell, exe string) string {
	line := "complete -C " + shellquote.Quote(exe) + " wisp ws\n"
	if shell == "zsh" {
		return "autoload -U +X bashcompinit && bashcompinit && " + line
	}
	return line
}

const completionUsage = "usage: wisp completion <zsh|bash>"

// RunCompletion is `wisp completion <zsh|bash>`, for your shell's startup:
// eval "$(wisp completion zsh)".
func RunCompletion(args []string) error {
	if len(args) != 1 || (args[0] != "zsh" && args[0] != "bash") {
		return errs.UsageText(completionUsage)
	}
	fmt.Print(completionScript(args[0], process.Self()))
	return nil
}

// HandleComplete answers the shell when it runs wisp to complete a word
// (COMP_LINE is set), and reports whether it did.
func HandleComplete() bool {
	line, ok := os.LookupEnv("COMP_LINE")
	if !ok {
		return false
	}
	if p, err := parsePoint(os.Getenv("COMP_POINT"), len(line)); err == nil {
		line = line[:p]
	}
	for _, s := range complete(line, completionNames()) {
		fmt.Println(s)
	}
	return true
}

func parsePoint(s string, max int) (int, error) {
	var p int
	if _, err := fmt.Sscanf(s, "%d", &p); err != nil || p < 0 || p > max {
		return 0, fmt.Errorf("bad COMP_POINT %q", s)
	}
	return p, nil
}

// completionNames are every task's name and each worktree's <task>/<repo>,
// a record from the old layout by its old name, read through wispd within
// ProbeBudget. When wispd isn't running it offers none, and kicks launchd
// without waiting (client.KickQuietly), so it answers the next Tab.
func completionNames() []string {
	p, err := client.DefaultPaths()
	if err != nil {
		return nil
	}
	return namesFrom(client.New(p.Socket, client.WithKind("cli")), p, client.KickDetached)
}

// namesFrom is completionNames through c, with p and kick for wispd's files
// and the kick.
func namesFrom(c *client.Client, p client.Paths, kick func() error) []string {
	its, err := items(context.Background(), c, client.ProbeBudget)
	if errors.Is(err, client.ErrDown) {
		client.KickQuietly(p, kick, time.Now())
	}
	if err != nil {
		return nil
	}
	return namesOf(its)
}

// namesOf are the names of the items with a worktree, and each worktree's
// address.
func namesOf(items []view.Item) []string {
	seen := map[string]bool{}
	for _, it := range items {
		if len(it.Repos) == 0 {
			continue
		}
		seen[it.Name] = true
		for _, r := range it.Repos {
			seen[r.Address] = true
		}
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
