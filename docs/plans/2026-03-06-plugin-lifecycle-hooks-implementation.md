# Plugin Lifecycle Hooks Implementation Plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Replace the hardcoded git-spice integration with a discoverable plugin system using HashiCorp go-plugin and gRPC.

**Architecture:** A `plugin` package defines a gRPC `WtPlugin` service with a single `Hook` RPC. A `Manager` discovers plugin binaries in `~/.config/wt/plugins/` matching `wt-plugin-*`, starts each as a subprocess per hook invocation via go-plugin, and dispatches lifecycle hooks. The `cmd/wt-plugin-gitspice` binary is the first plugin, replacing the hardcoded git-spice block.

**Tech Stack:** Go 1.25, `hashicorp/go-plugin` (gRPC transport), `protobuf`/`grpc` for the service definition, `BurntSushi/toml` (existing).

**Design doc:** `docs/plans/2026-03-06-plugin-lifecycle-hooks-design.md`

**Note:** This project has no git repo. Skip all git commit steps.

---

### Task 1: Install protobuf toolchain

**Step 1: Install protoc and Go generators**

Run:
```bash
brew install protobuf
go install google.golang.org/protobuf/cmd/protoc-gen-go@latest
go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest
```

**Step 2: Verify**

Run: `protoc --version && which protoc-gen-go && which protoc-gen-go-grpc`
Expected: All three found.

---

### Task 2: Add Go dependencies

**Files:**
- Modify: `go.mod`

**Step 1: Add dependencies**

Run:
```bash
cd ~/projects/wt && go get github.com/hashicorp/go-plugin google.golang.org/grpc google.golang.org/protobuf github.com/hashicorp/go-hclog
```

**Step 2: Verify**

Run: `grep hashicorp go.mod`
Expected: `github.com/hashicorp/go-plugin` present.

---

### Task 3: Create protobuf definition and generate code

**Files:**
- Create: `plugin/proto/plugin.proto`
- Generated: `plugin/proto/plugin.pb.go`
- Generated: `plugin/proto/plugin_grpc.pb.go`

**Step 1: Create the directory**

Run: `mkdir -p ~/projects/wt/plugin/proto`

**Step 2: Write `plugin/proto/plugin.proto`**

```protobuf
syntax = "proto3";
package proto;
option go_package = "wt/plugin/proto";

message HookRequest {
  string hook_name = 1;
  string branch_name = 2;
  string base_ref = 3;
  string worktree_path = 4;
  string session_name = 5;
}

message HookResponse {}

service WtPlugin {
  rpc Hook(HookRequest) returns (HookResponse);
}
```

**Step 3: Generate Go code**

Run:
```bash
cd ~/projects/wt && protoc --go_out=. --go_opt=paths=source_relative --go-grpc_out=. --go-grpc_opt=paths=source_relative plugin/proto/plugin.proto
```

**Step 4: Verify generated files exist**

Run: `ls plugin/proto/*.pb.go`
Expected: `plugin.pb.go` and `plugin_grpc.pb.go`.

---

### Task 4: Create `plugin/plugin.go`

**Files:**
- Create: `plugin/plugin.go`

This file defines: the `HookContext` struct, the `WtPlugin` interface, the go-plugin handshake config, the gRPC client/server wiring, and a `Serve` helper for plugin authors.

**Step 1: Write `plugin/plugin.go`**

```go
package plugin

import (
	"context"

	goplugin "github.com/hashicorp/go-plugin"
	"google.golang.org/grpc"

	pb "wt/plugin/proto"
)

// HookContext is the data passed to plugins at each lifecycle hook.
type HookContext struct {
	HookName     string
	BranchName   string
	BaseRef      string
	WorktreePath string
	SessionName  string
}

// WtPlugin is the interface that plugin binaries implement.
type WtPlugin interface {
	Hook(ctx context.Context, hookCtx *HookContext) error
}

// Handshake is shared between host and plugins.
var Handshake = goplugin.HandshakeConfig{
	ProtocolVersion:  1,
	MagicCookieKey:   "WT_PLUGIN",
	MagicCookieValue: "wt",
}

// PluginMap is the map of plugin types for go-plugin.
var PluginMap = map[string]goplugin.Plugin{
	"wt": &GRPCPlugin{},
}

// GRPCPlugin implements go-plugin's GRPCPlugin interface.
type GRPCPlugin struct {
	goplugin.Plugin
	Impl WtPlugin
}

func (p *GRPCPlugin) GRPCServer(broker *goplugin.GRPCBroker, s *grpc.Server) error {
	pb.RegisterWtPluginServer(s, &grpcServer{impl: p.Impl})
	return nil
}

func (p *GRPCPlugin) GRPCClient(ctx context.Context, broker *goplugin.GRPCBroker, c *grpc.ClientConn) (interface{}, error) {
	return &grpcClient{client: pb.NewWtPluginClient(c)}, nil
}

// grpcClient implements WtPlugin by calling the gRPC stub.
type grpcClient struct {
	client pb.WtPluginClient
}

func (c *grpcClient) Hook(ctx context.Context, hookCtx *HookContext) error {
	_, err := c.client.Hook(ctx, &pb.HookRequest{
		HookName:     hookCtx.HookName,
		BranchName:   hookCtx.BranchName,
		BaseRef:      hookCtx.BaseRef,
		WorktreePath: hookCtx.WorktreePath,
		SessionName:  hookCtx.SessionName,
	})
	return err
}

// grpcServer wraps a WtPlugin for the gRPC server side (inside the plugin binary).
type grpcServer struct {
	pb.UnimplementedWtPluginServer
	impl WtPlugin
}

func (s *grpcServer) Hook(ctx context.Context, req *pb.HookRequest) (*pb.HookResponse, error) {
	err := s.impl.Hook(ctx, &HookContext{
		HookName:     req.HookName,
		BranchName:   req.BranchName,
		BaseRef:      req.BaseRef,
		WorktreePath: req.WorktreePath,
		SessionName:  req.SessionName,
	})
	return &pb.HookResponse{}, err
}

// Serve starts the plugin gRPC server. Call this from the plugin binary's main().
func Serve(impl WtPlugin) {
	goplugin.Serve(&goplugin.ServeConfig{
		HandshakeConfig: Handshake,
		Plugins: map[string]goplugin.Plugin{
			"wt": &GRPCPlugin{Impl: impl},
		},
		GRPCServer: goplugin.DefaultGRPCServer,
	})
}
```

**Step 2: Verify it compiles**

Run: `cd ~/projects/wt && go build ./plugin/`
Expected: No errors.

---

### Task 5: Create `plugin/manager.go`

**Files:**
- Create: `plugin/manager.go`

The manager discovers plugin binaries and dispatches hooks. Plugins are started as short-lived subprocesses per hook invocation (not kept alive), avoiding orphan processes when `wt` does `syscall.Exec` for tmux attach.

**Step 1: Write `plugin/manager.go`**

```go
package plugin

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	hclog "github.com/hashicorp/go-hclog"
	goplugin "github.com/hashicorp/go-plugin"
)

// Manager discovers and dispatches hooks to plugins.
type Manager struct {
	pluginPaths []string
}

// NewManager scans ~/.config/wt/plugins/ for executables matching wt-plugin-*.
func NewManager() (*Manager, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	dir := filepath.Join(home, ".config", "wt", "plugins")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return &Manager{}, nil
		}
		return nil, err
	}

	var paths []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, "wt-plugin-") {
			continue
		}
		fullPath := filepath.Join(dir, name)
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.Mode()&0111 == 0 {
			continue
		}
		paths = append(paths, fullPath)
	}
	sort.Strings(paths)

	return &Manager{pluginPaths: paths}, nil
}

// RunHook dispatches a hook to all plugins in order. Fatals on first error.
func (m *Manager) RunHook(hookCtx *HookContext) error {
	for _, path := range m.pluginPaths {
		if err := m.runPluginHook(path, hookCtx); err != nil {
			return fmt.Errorf("plugin %s: %w", filepath.Base(path), err)
		}
	}
	return nil
}

func (m *Manager) runPluginHook(pluginPath string, hookCtx *HookContext) error {
	client := goplugin.NewClient(&goplugin.ClientConfig{
		HandshakeConfig:  Handshake,
		Plugins:          PluginMap,
		Cmd:              exec.Command(pluginPath),
		AllowedProtocols: []goplugin.Protocol{goplugin.ProtocolGRPC},
		Logger:           hclog.NewNullLogger(),
	})
	defer client.Kill()

	rpcClient, err := client.Client()
	if err != nil {
		return fmt.Errorf("failed to start: %w", err)
	}

	raw, err := rpcClient.Dispense("wt")
	if err != nil {
		return fmt.Errorf("failed to connect: %w", err)
	}

	p, ok := raw.(WtPlugin)
	if !ok {
		return fmt.Errorf("does not implement WtPlugin interface")
	}

	return p.Hook(context.Background(), hookCtx)
}
```

**Step 2: Verify it compiles**

Run: `cd ~/projects/wt && go build ./plugin/`
Expected: No errors.

---

### Task 6: Remove `GitSpice` from config

**Files:**
- Modify: `config/config.go:21` (remove GitSpice field)

**Step 1: Remove the field**

Remove this line from the `Config` struct in `config/config.go`:
```go
	GitSpice       bool     `toml:"git_spice"`
```

**Step 2: Verify it compiles**

Run: `cd ~/projects/wt && go build ./config/`
Expected: No errors.

---

### Task 7: Integrate plugin hooks into `cmd/create.go`

**Files:**
- Modify: `cmd/create.go`

**Changes:**
1. Add `"wt/plugin"` to imports
2. Initialize plugin manager after config load
3. Replace the hardcoded git-spice block (lines 49-61) with an `after-branch-create` hook
4. Add `after-worktree-create` hook after setup commands
5. Add `after-session-create` hook after window setup

**Step 1: Rewrite `cmd/create.go`**

```go
package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"wt/branch"
	"wt/config"
	"wt/plugin"
	"wt/tmux"
	"wt/worktree"
)

func RunCreate(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: wt create <branch-name> [base-ref]")
		os.Exit(1)
	}

	branchName := args[0]
	baseRef := ""
	if len(args) >= 2 {
		baseRef = args[1]
	}

	// Load config
	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}

	// Initialize plugin manager
	mgr, err := plugin.NewManager()
	if err != nil {
		fatal("failed to initialize plugins: %v", err)
	}

	// Resolve base ref: CLI arg > config default > HEAD (empty string)
	if baseRef == "" {
		baseRef = cfg.DefaultBaseRef
	}

	// Validate we're inside a git repo
	if err := exec.Command("git", "rev-parse", "--git-dir").Run(); err != nil {
		fatal("not inside a git repository")
	}

	// Create branch (idempotent)
	if err := branch.Create(branchName, baseRef); err != nil {
		fatal("failed to create branch: %v", err)
	}

	// Hook: after-branch-create
	if err := mgr.RunHook(&plugin.HookContext{
		HookName:   "after-branch-create",
		BranchName: branchName,
		BaseRef:    baseRef,
	}); err != nil {
		fatal("%v", err)
	}

	// Create worktree (idempotent)
	dirName := sanitizeName(branchName)
	wtPath := filepath.Join(cfg.WorktreeDir, dirName)
	wtExisted := worktree.Exists(wtPath)
	if err := worktree.Create(wtPath, branchName); err != nil {
		fatal("failed to create worktree: %v", err)
	}

	// Run setup commands only if we just created the worktree
	if !wtExisted {
		for _, setupCmd := range cfg.SetupCommands {
			fmt.Printf("wt: running setup: %s\n", setupCmd)
			cmd := exec.Command("sh", "-c", setupCmd)
			cmd.Dir = wtPath
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			if err := cmd.Run(); err != nil {
				fatal("setup command failed (%s): %v", setupCmd, err)
			}
		}
	}

	// Hook: after-worktree-create
	if err := mgr.RunHook(&plugin.HookContext{
		HookName:     "after-worktree-create",
		BranchName:   branchName,
		BaseRef:      baseRef,
		WorktreePath: wtPath,
	}); err != nil {
		fatal("%v", err)
	}

	// Create tmux session (idempotent)
	sessionName := sanitizeName(branchName)
	sessionExisted := tmux.SessionExists(sessionName)
	if err := tmux.CreateSession(sessionName, wtPath); err != nil {
		fatal("failed to create tmux session: %v", err)
	}

	// Create windows only if we just created the session
	if !sessionExisted && len(cfg.Windows) > 0 {
		// Rename window 0 to first configured window
		first := cfg.Windows[0]
		if err := tmux.RenameWindow(sessionName, first.Name); err != nil {
			fatal("failed to rename window: %v", err)
		}
		if first.Command != "" {
			if err := tmux.SendCommand(sessionName, first.Name, first.Command); err != nil {
				fatal("failed to send command to window %s: %v", first.Name, err)
			}
		}

		// Create remaining windows
		for _, w := range cfg.Windows[1:] {
			if err := tmux.CreateWindow(sessionName, w.Name, wtPath); err != nil {
				fatal("failed to create window %s: %v", w.Name, err)
			}
			if w.Command != "" {
				if err := tmux.SendCommand(sessionName, w.Name, w.Command); err != nil {
					fatal("failed to send command to window %s: %v", w.Name, err)
				}
			}
		}

		// Select the first window
		exec.Command("tmux", "select-window", "-t", sessionName+":0").Run()
	}

	// Hook: after-session-create
	if err := mgr.RunHook(&plugin.HookContext{
		HookName:     "after-session-create",
		BranchName:   branchName,
		BaseRef:      baseRef,
		WorktreePath: wtPath,
		SessionName:  sessionName,
	}); err != nil {
		fatal("%v", err)
	}

	// Attach or switch
	if err := tmux.AttachOrSwitch(sessionName); err != nil {
		fatal("failed to attach to tmux session: %v", err)
	}
}

func sanitizeName(name string) string {
	// Strip prefix up to and including first /
	if i := strings.Index(name, "/"); i != -1 {
		name = name[i+1:]
	}
	// Replace remaining / with -
	name = strings.ReplaceAll(name, "/", "-")
	// Replace . with _
	name = strings.ReplaceAll(name, ".", "_")
	return name
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "wt: "+format+"\n", args...)
	os.Exit(1)
}
```

**Step 2: Verify it compiles**

Run: `cd ~/projects/wt && go build ./cmd/`
Expected: No errors.

---

### Task 8: Integrate plugin hooks into `cmd/delete.go`

**Files:**
- Modify: `cmd/delete.go`

**Changes:**
1. Add `"wt/plugin"` to imports
2. Initialize plugin manager after config load
3. Add `before-session-kill` hook before `tmux.KillSession`
4. Add `after-worktree-remove` hook after `worktree.Remove`

**Step 1: Rewrite `cmd/delete.go`**

```go
package cmd

import (
	"fmt"
	"os"
	"path/filepath"

	"wt/config"
	"wt/plugin"
	"wt/tmux"
	"wt/worktree"
)

func RunDelete(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: wt delete <branch-name>")
		os.Exit(1)
	}

	branchName := args[0]

	// Load config
	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}

	// Initialize plugin manager
	mgr, err := plugin.NewManager()
	if err != nil {
		fatal("failed to initialize plugins: %v", err)
	}

	sessionName := sanitizeName(branchName)
	dirName := sanitizeName(branchName)
	wtPath := filepath.Join(cfg.WorktreeDir, dirName)

	// If we're inside the target session, switch away first
	if tmux.CurrentSession() == sessionName {
		if err := tmux.SwitchToLastOrDetach(); err != nil {
			fatal("failed to switch away from session: %v", err)
		}
	}

	// Hook: before-session-kill
	if err := mgr.RunHook(&plugin.HookContext{
		HookName:     "before-session-kill",
		BranchName:   branchName,
		WorktreePath: wtPath,
		SessionName:  sessionName,
	}); err != nil {
		fatal("%v", err)
	}

	// Kill tmux session (idempotent)
	if err := tmux.KillSession(sessionName); err != nil {
		fatal("failed to kill tmux session: %v", err)
	}

	// Remove worktree (idempotent)
	if err := worktree.Remove(wtPath); err != nil {
		fatal("failed to remove worktree: %v", err)
	}

	// Hook: after-worktree-remove
	if err := mgr.RunHook(&plugin.HookContext{
		HookName:     "after-worktree-remove",
		BranchName:   branchName,
		WorktreePath: wtPath,
		SessionName:  sessionName,
	}); err != nil {
		fatal("%v", err)
	}

	fmt.Printf("wt: deleted session and worktree for %s\n", branchName)
}
```

**Step 2: Verify full build**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: Binary produced with no errors.

---

### Task 9: Create `wt-plugin-gitspice`

**Files:**
- Create: `cmd/wt-plugin-gitspice/main.go`

This is a standalone binary that implements the `WtPlugin` interface. It only acts on the `after-branch-create` hook, running `gs branch track`.

**Step 1: Create the directory**

Run: `mkdir -p ~/projects/wt/cmd/wt-plugin-gitspice`

**Step 2: Write `cmd/wt-plugin-gitspice/main.go`**

```go
package main

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"wt/plugin"
)

type gitSpicePlugin struct{}

func (p *gitSpicePlugin) Hook(ctx context.Context, hookCtx *plugin.HookContext) error {
	if hookCtx.HookName != "after-branch-create" {
		return nil
	}

	args := []string{"branch", "track", hookCtx.BranchName}
	if hookCtx.BaseRef != "" {
		args = append(args, "--base", hookCtx.BaseRef)
	}

	cmd := exec.Command("gs", args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(string(output)), err)
	}
	return nil
}

func main() {
	plugin.Serve(&gitSpicePlugin{})
}
```

**Step 3: Build the plugin binary**

Run: `cd ~/projects/wt && go build -o wt-plugin-gitspice ./cmd/wt-plugin-gitspice/`
Expected: Binary produced with no errors.

---

### Task 10: Install and verify

**Step 1: Install wt binary**

Run:
```bash
cd ~/projects/wt && go install . && cp "$(go env GOPATH)/bin/wt" ~/.local/bin/wt
```

**Step 2: Install gitspice plugin**

Run:
```bash
mkdir -p ~/.config/wt/plugins && cp ~/projects/wt/wt-plugin-gitspice ~/.config/wt/plugins/wt-plugin-gitspice
```

**Step 3: Remove old `git_spice` config line**

Remove `git_spice = true` from `~/.config/wt/config.toml` — the plugin replaces it.

**Step 4: Run go vet**

Run: `cd ~/projects/wt && go vet ./...`
Expected: No errors.

**Step 5: Verify help**

Run: `wt help`
Expected: Usage text unchanged.
