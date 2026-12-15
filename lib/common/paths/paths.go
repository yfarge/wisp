// Package paths is file paths, with no business meaning.
package paths

import (
	"path/filepath"
	"strings"
)

// Real is p with symlinks resolved as far as it exists: a missing path
// is judged by the folder it was in.
func Real(p string) string {
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	parent := filepath.Dir(p)
	if parent == p {
		return p
	}
	return filepath.Join(Real(parent), filepath.Base(p))
}

// Inside reports whether path is strictly inside root.
func Inside(path, root string) bool {
	if path == "" || root == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, "../")
}

// Moved gives a path's new place after the folder from moved to to; a
// path outside from is unchanged.
func Moved(p, from, to string) string {
	if p == "" || from == "" {
		return p
	}
	if p == from {
		return to
	}
	if strings.HasPrefix(p, from+string(filepath.Separator)) {
		return to + p[len(from):]
	}
	return p
}
