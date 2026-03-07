package config

import "strings"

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

	// Convert colon syntax (git@host:path) to slash
	if colon := strings.Index(s, ":"); colon != -1 {
		rest := s[colon+1:]
		if !strings.HasPrefix(rest, "/") && !strings.HasPrefix(rest, "//") {
			s = s[:colon] + "/" + rest
		}
	}

	// Strip .git suffix
	s = strings.TrimSuffix(s, ".git")

	// Strip trailing slash
	s = strings.TrimRight(s, "/")

	return s
}
