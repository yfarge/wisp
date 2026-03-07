# wt-plugin-gitspice Implementation Plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Create a standalone wt plugin that tracks every branch with git-spice, supporting stacking via `--base`.

**Architecture:** Sibling Go module at `~/projects/wt-plugin-gitspice` that implements `WtPlugin` via gRPC. On `after-worktree-create`, runs `gs branch track [--base <ref>]` inside the worktree. All other hooks are no-ops.

**Tech Stack:** Go 1.25, hashicorp/go-plugin (gRPC), wt plugin API (local replace directive).

**Note:** This project has no git repo. Skip all git commit steps.

---

### Task 1: Scaffold the Go module

**Files:**
- Create: `~/projects/wt-plugin-gitspice/go.mod`

**Step 1: Create directory**

Run:
```bash
mkdir -p ~/projects/wt-plugin-gitspice
```

**Step 2: Initialize Go module**

Run:
```bash
cd ~/projects/wt-plugin-gitspice && go mod init wt-plugin-gitspice
```

**Step 3: Add replace directive for local wt module**

In `go.mod`, add after the module line:

```
require wt v0.0.0

replace wt => ../wt
```

**Step 4: Tidy dependencies**

Run:
```bash
cd ~/projects/wt-plugin-gitspice && go mod tidy
```

Expected: `go.mod` and `go.sum` created with all transitive dependencies resolved.

---

### Task 2: Implement the plugin

**Files:**
- Create: `~/projects/wt-plugin-gitspice/main.go`

**Step 1: Write `main.go`**

```go
package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"

	"wt/plugin"
)

type gitspicePlugin struct{}

func (p *gitspicePlugin) Hook(ctx context.Context, hookCtx *plugin.HookContext) error {
	if hookCtx.HookName != "after-worktree-create" {
		return nil
	}

	args := []string{"branch", "track"}
	if hookCtx.BaseRef != "" {
		args = append(args, "--base", hookCtx.BaseRef)
	}

	cmd := exec.CommandContext(ctx, "gs", args...)
	cmd.Dir = hookCtx.WorktreePath
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("gs branch track failed: %w", err)
	}
	return nil
}

func main() {
	plugin.Serve(&gitspicePlugin{})
}
```

**Step 2: Tidy and verify it compiles**

Run:
```bash
cd ~/projects/wt-plugin-gitspice && go mod tidy && go build -o wt-plugin-gitspice .
```

Expected: Binary `wt-plugin-gitspice` created with no errors.

---

### Task 3: Install the plugin via wt

**Step 1: Copy binary to plugins directory**

Run:
```bash
mkdir -p ~/.config/wt/plugins && cp ~/projects/wt-plugin-gitspice/wt-plugin-gitspice ~/.config/wt/plugins/gitspice
```

Note: We name the installed binary `gitspice` (no prefix needed — we dropped the `wt-plugin-` convention).

**Step 2: Verify wt sees the plugin**

Run:
```bash
wt create test-gitspice-plugin 2>&1 | head -5
```

Expected: Should attempt to run, and if `gs` is installed, the plugin will fire on `after-worktree-create`. If not in a git repo, wt will error at "not inside a git repository" — that's fine, it confirms the binary loads.

**Step 3: Clean up test (if created)**

If the above created any resources, clean up:
```bash
wt delete test-gitspice-plugin 2>/dev/null; true
```

**Step 4: Verify final project structure**

Run:
```bash
find ~/projects/wt-plugin-gitspice -type f | sort
```

Expected:
```
~/projects/wt-plugin-gitspice/go.mod
~/projects/wt-plugin-gitspice/go.sum
~/projects/wt-plugin-gitspice/main.go
~/projects/wt-plugin-gitspice/wt-plugin-gitspice
```
