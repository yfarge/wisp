package git

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Unsaved is the work only a worktree holds: its uncommitted changes, and
// its commits that no remote has.
type Unsaved struct{ Dirty, Unpushed int }

// UnsavedIn counts the worktree at path's unsaved work. err says git
// couldn't tell, which is no reason to think nothing would be lost.
func UnsavedIn(ctx context.Context, path string) (Unsaved, error) {
	out, err := StatusPorcelain(ctx, path)
	if err != nil {
		return Unsaved{}, fmt.Errorf("git status: %v", gitErr(err))
	}
	dirty := countLines(string(out))
	out, err = UnpushedCount(ctx, path)
	if err != nil {
		return Unsaved{}, fmt.Errorf("git rev-list: %v", gitErr(err))
	}
	unpushed, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return Unsaved{}, fmt.Errorf("git rev-list: %v", err)
	}
	return Unsaved{Dirty: dirty, Unpushed: unpushed}, nil
}

// gitErr is git's own message when it gave one: the last line it wrote.
func gitErr(err error) string {
	lines := strings.Split(strings.TrimSpace(Stderr(err)), "\n")
	if msg := lines[len(lines)-1]; msg != "" {
		return msg
	}
	return err.Error()
}

func countLines(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}
