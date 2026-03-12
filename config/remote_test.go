package config

import "testing"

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
