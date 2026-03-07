package config

import (
	"os/exec"
	"strings"
)

// DetectRemoteURL returns the origin remote URL for the git repo in the
// current directory. Returns empty string if no remote is configured.
func DetectRemoteURL() string {
	out, err := exec.Command("git", "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// NormalizeRemoteURL converts a git remote URL (https, ssh, git@ formats)
// into a normalized form like "github.com/acme/app" for use as config keys.
func NormalizeRemoteURL(raw string) string {
	if raw == "" {
		return ""
	}

	s := raw

	// Strip ssh:// or https:// protocol
	for _, prefix := range []string{"ssh://", "https://", "http://"} {
		s = strings.TrimPrefix(s, prefix)
	}

	// Strip user@ prefix (e.g., git@)
	if at := strings.Index(s, "@"); at != -1 {
		s = s[at+1:]
	}

	// Convert colon syntax (git@host:path) to slash, handling host:port/path
	if colon := strings.Index(s, ":"); colon != -1 {
		rest := s[colon+1:]
		if strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, "//") {
			// Already slash-separated (e.g., after stripping ssh:// protocol)
		} else if slash := strings.Index(rest, "/"); slash != -1 && isNumeric(rest[:slash]) {
			// Port number: host:port/path -> host/path
			s = s[:colon] + rest[slash:]
		} else {
			// Colon syntax: host:owner/repo -> host/owner/repo
			s = s[:colon] + "/" + rest
		}
	}

	// Strip .git suffix
	s = strings.TrimSuffix(s, ".git")

	// Strip trailing slash
	s = strings.TrimRight(s, "/")

	return s
}

func isNumeric(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// SetupCommandsForRepo returns the setup commands for the repo matching the
// given remote URL. Returns nil if no match is found.
func (c *Config) SetupCommandsForRepo(remoteURL string) []string {
	if len(c.Repos) == 0 {
		return nil
	}

	normalized := NormalizeRemoteURL(remoteURL)
	if normalized == "" {
		return nil
	}

	if repo, ok := c.Repos[normalized]; ok {
		return repo.SetupCommands
	}
	return nil
}
