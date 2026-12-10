package wire

import "runtime/debug"

const revisionLen = 12

// BuildOf names a binary's build: the first 12 characters of vcs.revision,
// with "+dirty" when vcs.modified is true; "devel" with no VCS settings.
func BuildOf(info *debug.BuildInfo, ok bool) string {
	if !ok || info == nil {
		return "devel"
	}
	var rev string
	var dirty bool
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if rev == "" {
		return "devel"
	}
	if len(rev) > revisionLen {
		rev = rev[:revisionLen]
	}
	if dirty {
		rev += "+dirty"
	}
	return rev
}

// ThisBuild names the running binary's build.
func ThisBuild() string { return BuildOf(debug.ReadBuildInfo()) }
