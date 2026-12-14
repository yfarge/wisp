package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/migrate"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-repo/repo"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/wire"
)

// importRecords is POST /v1/import, wisp import: it imports the old JSON
// records in LegacyDir into the database (task.Import), or on a dry run
// says what it would, when database/import lets the caller (only you),
// then adopts the worktrees under worktree_dir that have no record, as
// archived. It answers the lines wisp import says: the import's, then the
// config's warnings, then the adoption's. A failure after the import keeps
// the import's lines. One that isn't a dry run wakes (Wake) as it ends.
func (d Deps) importRecords(w http.ResponseWriter, r *http.Request) {
	var in wire.Import
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		d.reply(w, nil, errs.New(errs.Usage, "reading the import: %v", err))
		return
	}
	if err := check.Check(r.Context(), "database", "import", check.Facts{}); err != nil {
		d.reply(w, nil, err)
		return
	}
	dir := d.LegacyDir
	if dir == "" {
		d.reply(w, nil, errs.New(errs.Internal, "this wispd has no folder of old records"))
		return
	}
	if !in.DryRun {
		defer d.wake() // what it wrote reaches the task watch
	}
	save := migrate.SaveOldLayout(d.Store)
	rep, err := task.Import(d.Store, dir, worktree.IsWorktree, save, in.DryRun)
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	var lines []wire.Line
	say := func(format string, args ...any) { lines = append(lines, lineOn(fmt.Sprintf(format, args...), true)) }
	names := func(label string, names []string) {
		if len(names) == 0 {
			return
		}
		say("  %s (%d):", label, len(names))
		for _, n := range names {
			say("    %s", n)
		}
	}
	verb := "imported"
	if in.DryRun {
		verb = "would import"
	}
	if len(rep.Imported)+len(rep.Skipped) == 0 {
		say("wisp: no JSON records in %s; nothing to import", dir)
	} else {
		say("wisp: %s %d records from %s into %s", verb, len(rep.Imported), dir, d.Store.Path)
		names("already in the database", rep.Skipped)
		names("worktree missing (flagged; wisp prune will offer to remove them)", rep.Missing)
		if rep.MovedTo != "" {
			say("wisp: the JSON records are kept in %s", rep.MovedTo)
		} else if in.DryRun {
			say("wisp: then %s would move to %s.bak", dir, strings.TrimRight(dir, "/"))
		}
	}

	// Adoption, as wisp import did once the import's lines were said.
	cfg, warnings, err := d.loadConfig()
	if err != nil {
		d.replyAfter(w, lines, err)
		return
	}
	lines = append(lines, configLines(warnings)...)
	oldRoot := cfg.Worktree.OldRoot
	if oldRoot == "" {
		d.reply(w, wire.Said{Lines: lines}, nil)
		return
	}
	adopted, err := task.Adopt(d.Store, oldRoot, worktree.IsLinked, func(p string) string { return repo.Of(r.Context(), p) }, save, in.DryRun)
	if err != nil {
		d.replyAfter(w, lines, errs.New(errs.Internal, "adopting worktrees: %w", err))
		return
	}
	verb = "adopted"
	if in.DryRun {
		verb = "would adopt"
	}
	if n := len(adopted.Adopted); n > 0 {
		noun := "worktrees"
		if n == 1 {
			noun = "worktree"
		}
		say("wisp: %s %d %s under %s with no record, as archived:", verb, n, noun, oldRoot)
		for _, name := range adopted.Adopted {
			say("    %s", name)
		}
	}
	names("not adopted: the folder name can't be a task name", adopted.BadName)
	d.reply(w, wire.Said{Lines: lines}, nil)
}
