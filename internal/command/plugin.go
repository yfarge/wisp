package command

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"wt/plugin"
)

func RunPlugin(args []string) {
	if len(args) < 1 {
		printPluginUsage()
		os.Exit(1)
	}

	switch args[0] {
	case "install":
		runPluginInstall(args[1:])
	case "install-local":
		runPluginInstallLocal(args[1:])
	case "remove":
		runPluginRemove(args[1:])
	case "list":
		runPluginList(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "unknown plugin command: %s\n\n", args[0])
		printPluginUsage()
		os.Exit(1)
	}
}

func printPluginUsage() {
	fmt.Print(`Usage:
  wt plugin install <go-import-path>
  wt plugin install-local <path>
  wt plugin remove <name>
  wt plugin list [--json]
`)
}

func pluginsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		fatal("failed to get home directory: %v", err)
	}
	return filepath.Join(home, ".config", "wt", "plugins")
}

func runPluginInstall(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: wt plugin install <go-import-path>")
		os.Exit(1)
	}

	source := args[0]
	target := source + "@latest"

	// Derive binary name from last segment of import path
	binaryName := filepath.Base(source)

	dir := pluginsDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		fatal("failed to create plugins directory: %v", err)
	}

	// Run go install into a temp GOBIN
	tmpDir, err := os.MkdirTemp("", "wt-plugin-install-*")
	if err != nil {
		fatal("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	fmt.Printf("wt: installing %s...\n", source)
	cmd := exec.Command("go", "install", target)
	cmd.Env = append(os.Environ(), "GOBIN="+tmpDir)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fatal("go install failed: %v", err)
	}

	// Copy binary to plugins dir
	srcPath := filepath.Join(tmpDir, binaryName)
	dstPath := filepath.Join(dir, binaryName)

	data, err := os.ReadFile(srcPath)
	if err != nil {
		fatal("failed to read installed binary: %v", err)
	}
	if err := os.WriteFile(dstPath, data, 0755); err != nil {
		fatal("failed to write plugin binary: %v", err)
	}

	// Update manifest
	manifest, err := plugin.LoadManifest()
	if err != nil {
		fatal("failed to load manifest: %v", err)
	}
	manifest.Add(plugin.ManifestEntry{
		Name:        binaryName,
		Source:      source,
		Version:     "latest",
		InstalledAt: time.Now().UTC(),
	})
	if err := plugin.SaveManifest(manifest); err != nil {
		fatal("failed to save manifest: %v", err)
	}

	fmt.Printf("wt: installed %s\n", binaryName)
}

func runPluginInstallLocal(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: wt plugin install-local <path>")
		os.Exit(1)
	}

	srcDir, err := filepath.Abs(args[0])
	if err != nil {
		fatal("failed to resolve path: %v", err)
	}

	// Derive binary name from directory, strip wt-plugin- prefix
	binaryName := filepath.Base(srcDir)
	installedName := strings.TrimPrefix(binaryName, "wt-plugin-")

	dir := pluginsDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		fatal("failed to create plugins directory: %v", err)
	}

	// Build into a temp directory
	tmpDir, err := os.MkdirTemp("", "wt-plugin-install-*")
	if err != nil {
		fatal("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	tmpBinary := filepath.Join(tmpDir, installedName)

	fmt.Printf("wt: installing from %s...\n", srcDir)
	cmd := exec.Command("go", "build", "-o", tmpBinary, ".")
	cmd.Dir = srcDir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fatal("go build failed: %v", err)
	}

	// Copy binary to plugins dir
	dstPath := filepath.Join(dir, installedName)
	data, err := os.ReadFile(tmpBinary)
	if err != nil {
		fatal("failed to read built binary: %v", err)
	}
	if err := os.WriteFile(dstPath, data, 0755); err != nil {
		fatal("failed to write plugin binary: %v", err)
	}

	// Update manifest
	manifest, err := plugin.LoadManifest()
	if err != nil {
		fatal("failed to load manifest: %v", err)
	}
	manifest.Add(plugin.ManifestEntry{
		Name:        installedName,
		Source:      srcDir,
		Version:     "local",
		InstalledAt: time.Now().UTC(),
	})
	if err := plugin.SaveManifest(manifest); err != nil {
		fatal("failed to save manifest: %v", err)
	}

	fmt.Printf("wt: installed %s\n", installedName)
}

func runPluginRemove(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: wt plugin remove <name>")
		os.Exit(1)
	}

	name := args[0]
	dir := pluginsDir()

	// Remove binary
	binaryPath := filepath.Join(dir, name)
	if err := os.Remove(binaryPath); err != nil && !os.IsNotExist(err) {
		fatal("failed to remove plugin binary: %v", err)
	}

	// Update manifest
	manifest, err := plugin.LoadManifest()
	if err != nil {
		fatal("failed to load manifest: %v", err)
	}
	manifest.Remove(name)
	if err := plugin.SaveManifest(manifest); err != nil {
		fatal("failed to save manifest: %v", err)
	}

	fmt.Printf("wt: removed %s\n", name)
}

func runPluginList(args []string) {
	jsonOutput := false
	for _, arg := range args {
		if arg == "--json" {
			jsonOutput = true
		}
	}

	manifest, err := plugin.LoadManifest()
	if err != nil {
		fatal("failed to load manifest: %v", err)
	}

	if jsonOutput {
		if manifest.Plugins == nil {
			manifest.Plugins = []plugin.ManifestEntry{}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		enc.Encode(manifest.Plugins)
		return
	}

	if len(manifest.Plugins) == 0 {
		fmt.Println("No plugins installed.")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tSOURCE\tVERSION")
	for _, p := range manifest.Plugins {
		fmt.Fprintf(w, "%s\t%s\t%s\n", p.Name, p.Source, p.Version)
	}
	w.Flush()
}
