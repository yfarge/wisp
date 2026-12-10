package command

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
)

// claudeStatePath is the file where Claude Code records which folders you
// trust: .claude.json in CLAUDE_CONFIG_DIR when that is set, otherwise in
// your home folder.
func claudeStatePath() (string, error) {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, ".claude.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude.json"), nil
}

// trustFolder marks dir as trusted in the contents of .claude.json and
// keeps everything else as it was. Claude Code treats a trusted folder's
// subfolders as trusted too, so trusting the tasks folder spares every new
// task's agent the "do you trust this folder?" prompt. It reports whether
// anything changed.
func trustFolder(raw []byte, dir string) ([]byte, bool, error) {
	top := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &top); err != nil {
			return nil, false, err
		}
	}
	projects := map[string]map[string]json.RawMessage{}
	if p, ok := top["projects"]; ok {
		if err := json.Unmarshal(p, &projects); err != nil {
			return nil, false, err
		}
	}
	entry := projects[dir]
	if string(entry["hasTrustDialogAccepted"]) == "true" {
		return raw, false, nil
	}
	if entry == nil {
		entry = map[string]json.RawMessage{}
	}
	entry["hasTrustDialogAccepted"] = json.RawMessage("true")
	projects[dir] = entry
	p, err := json.Marshal(projects)
	if err != nil {
		return nil, false, err
	}
	top["projects"] = p
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(top); err != nil {
		return nil, false, err
	}
	return out.Bytes(), true, nil
}

// trustTasksFolder trusts dir in Claude Code's state file, writing it
// through a temporary file and a rename the way Claude Code does, so a
// reader never sees half a file. It reports whether it changed anything.
func trustTasksFolder(dir string) (bool, error) {
	path, err := claudeStatePath()
	if err != nil {
		return false, err
	}
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	updated, changed, err := trustFolder(raw, dir)
	if err != nil || !changed {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	tmp := path + ".wisp-tmp"
	if err := os.WriteFile(tmp, updated, 0o600); err != nil {
		return false, err
	}
	return true, os.Rename(tmp, path)
}
