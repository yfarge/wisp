package config

import "testing"

func TestSetupCommandsForRepo(t *testing.T) {
	cfg := &Config{
		Repos: map[string]RepoConfig{
			"github.com/acme/frontend": {
				SetupCommands: []string{"npm install"},
			},
			"github.com/acme/api": {
				SetupCommands: []string{"go mod download"},
			},
		},
	}

	tests := []struct {
		name      string
		remoteURL string
		wantLen   int
		wantFirst string
	}{
		{"exact match", "github.com/acme/frontend", 1, "npm install"},
		{"https url", "https://github.com/acme/frontend.git", 1, "npm install"},
		{"ssh url", "git@github.com:acme/api.git", 1, "go mod download"},
		{"no match", "github.com/other/repo", 0, ""},
		{"empty url", "", 0, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := cfg.SetupCommandsForRepo(tt.remoteURL)
			if len(got) != tt.wantLen {
				t.Errorf("SetupCommandsForRepo(%q) len = %d, want %d", tt.remoteURL, len(got), tt.wantLen)
			}
			if tt.wantLen > 0 && got[0] != tt.wantFirst {
				t.Errorf("SetupCommandsForRepo(%q)[0] = %q, want %q", tt.remoteURL, got[0], tt.wantFirst)
			}
		})
	}
}

func TestSetupCommandsForRepoNilRepos(t *testing.T) {
	cfg := &Config{}
	got := cfg.SetupCommandsForRepo("https://github.com/acme/app.git")
	if got != nil {
		t.Errorf("expected nil, got %v", got)
	}
}

func TestNormalizeRemoteURL(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"https with .git", "https://github.com/acme/app.git", "github.com/acme/app"},
		{"https without .git", "https://github.com/acme/app", "github.com/acme/app"},
		{"ssh colon syntax", "git@github.com:acme/app.git", "github.com/acme/app"},
		{"ssh colon no .git", "git@github.com:acme/app", "github.com/acme/app"},
		{"ssh protocol", "ssh://git@github.com/acme/app.git", "github.com/acme/app"},
		{"ssh protocol no .git", "ssh://git@github.com/acme/app", "github.com/acme/app"},
		{"https trailing slash", "https://github.com/acme/app/", "github.com/acme/app"},
		{"ssh with port", "ssh://git@gitlab.corp.com:2222/team/repo.git", "gitlab.corp.com/team/repo"},
		{"already normalized", "github.com/acme/app", "github.com/acme/app"},
		{"empty string", "", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NormalizeRemoteURL(tt.input)
			if got != tt.want {
				t.Errorf("NormalizeRemoteURL(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}
