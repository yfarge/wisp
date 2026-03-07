package plugin

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	hclog "github.com/hashicorp/go-hclog"
	goplugin "github.com/hashicorp/go-plugin"
)

// Manager discovers and dispatches hooks to plugins.
type Manager struct {
	pluginPaths []string
}

// NewManager scans ~/.config/wt/plugins/ for executables.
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
		if name == ".manifest.json" {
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
