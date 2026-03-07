# git-spice Integration Implementation Plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Optionally track branches created by `wt` with git-spice so they participate in stacking workflows.

**Architecture:** Add a `git_spice` bool to the Config struct. When enabled, run `gs branch track` after branch creation in the create command.

**Tech Stack:** Go 1.25, git-spice CLI (`gs`)

**Design doc:** `docs/plans/2026-03-06-git-spice-integration-design.md`

**Note:** This project has no git repo. Skip all git commit steps.

---

### Task 1: Add `GitSpice` field to Config

**Files:**
- Modify: `config/config.go:16-21` (Config struct)

**Step 1: Add the field**

Add `GitSpice bool` to the `Config` struct at `config/config.go:16-21`, after the `SetupCommands` field:

```go
type Config struct {
	WorktreeDir    string   `toml:"worktree_dir"`
	DefaultBaseRef string   `toml:"default_base_ref"`
	Windows        []Window `toml:"windows"`
	SetupCommands  []string `toml:"setup_commands"`
	GitSpice       bool     `toml:"git_spice"`
}
```

No change to `defaults()` needed — Go zero-value for `bool` is `false`.

**Step 2: Verify it compiles**

Run: `cd ~/projects/wt && go build ./config/`
Expected: No errors.

---

### Task 2: Track branch with git-spice in create command

**Files:**
- Modify: `cmd/create.go:44-47` (after branch creation)

**Step 1: Add git-spice tracking after branch creation**

In `cmd/create.go`, after the "Create branch (idempotent)" block (line 47), add:

```go
	// Track branch with git-spice if enabled
	if cfg.GitSpice {
		args := []string{"branch", "track", branchName}
		if baseRef != "" {
			args = append(args, "--base", baseRef)
		}
		cmd := exec.Command("gs", args...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			fatal("failed to track branch with git-spice: %v", err)
		}
	}
```

**Step 2: Verify full build**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: Binary produced with no errors.

---

### Task 3: Install and verify

**Step 1: Install**

Run: `cd ~/projects/wt && go install . && cp "$(go env GOPATH)/bin/wt" ~/.local/bin/wt`
Expected: `wt` updated on PATH.

**Step 2: Verify help still works**

Run: `wt help`
Expected: Usage text unchanged (no user-facing changes for this feature).
