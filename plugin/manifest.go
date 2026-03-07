package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

type ManifestEntry struct {
	Name        string    `json:"name"`
	Source      string    `json:"source"`
	Version     string    `json:"version"`
	InstalledAt time.Time `json:"installed_at"`
}

type Manifest struct {
	Plugins []ManifestEntry `json:"plugins"`
}

func manifestPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "wt", "plugins", ".manifest.json"), nil
}

func LoadManifest() (*Manifest, error) {
	path, err := manifestPath()
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Manifest{}, nil
		}
		return nil, err
	}

	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

func SaveManifest(m *Manifest) error {
	path, err := manifestPath()
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}

	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

func (m *Manifest) Add(entry ManifestEntry) {
	for i, e := range m.Plugins {
		if e.Name == entry.Name {
			m.Plugins[i] = entry
			return
		}
	}
	m.Plugins = append(m.Plugins, entry)
}

func (m *Manifest) Remove(name string) bool {
	for i, e := range m.Plugins {
		if e.Name == name {
			m.Plugins = append(m.Plugins[:i], m.Plugins[i+1:]...)
			return true
		}
	}
	return false
}
