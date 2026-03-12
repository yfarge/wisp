package workspace

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

type Workspace struct {
	Name         string    `json:"name"`
	Repo         string    `json:"repo"`
	RepoName     string    `json:"repo_name"`
	WorktreePath string    `json:"worktree_path"`
	CreatedAt    time.Time `json:"created_at"`
}

// SessionName returns the tmux session name for this workspace.
func (w *Workspace) SessionName() string {
	if w.RepoName == "" {
		return w.Name
	}
	return w.RepoName + "/" + w.Name
}

var validName = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func ValidateName(name string) error {
	if !validName.MatchString(name) {
		return fmt.Errorf("invalid workspace name '%s': must contain only alphanumeric characters, hyphens, and underscores", name)
	}
	return nil
}

// stateDir returns the directory where workspace records are stored.
// Uses WS_STATE_DIR env var for testing, otherwise ~/.config/ws/workspaces.
func stateDir() (string, error) {
	if d := os.Getenv("WS_STATE_DIR"); d != "" {
		return d, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "ws", "workspaces"), nil
}

func pathFor(name string) (string, error) {
	dir, err := stateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name+".json"), nil
}

func Save(w *Workspace) error {
	dir, err := stateDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	p, err := pathFor(w.Name)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, data, 0644)
}

func Load(name string) (*Workspace, error) {
	p, err := pathFor(name)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("workspace '%s' not found", name)
		}
		return nil, fmt.Errorf("workspace '%s': %w", name, err)
	}
	var w Workspace
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, err
	}
	return &w, nil
}

func Exists(name string) bool {
	p, err := pathFor(name)
	if err != nil {
		return false
	}
	_, err = os.Stat(p)
	return err == nil
}

func Delete(name string) error {
	p, err := pathFor(name)
	if err != nil {
		return err
	}
	return os.Remove(p)
}

func List() ([]*Workspace, error) {
	dir, err := stateDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var result []*Workspace
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		name := e.Name()[:len(e.Name())-5] // strip .json
		w, err := Load(name)
		if err != nil {
			continue
		}
		result = append(result, w)
	}
	return result, nil
}
