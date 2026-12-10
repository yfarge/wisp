package wire

import (
	"runtime/debug"
	"testing"
)

func TestBuildOfNamesTheRevision(t *testing.T) {
	rev := "0123456789abcdef0123456789abcdef01234567"
	settings := func(modified string) *debug.BuildInfo {
		return &debug.BuildInfo{Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: rev},
			{Key: "vcs.modified", Value: modified},
		}}
	}
	for _, tc := range []struct {
		name string
		info *debug.BuildInfo
		ok   bool
		want string
	}{
		{"clean", settings("false"), true, "0123456789ab"},
		{"dirty", settings("true"), true, "0123456789ab+dirty"},
		{"no vcs settings", &debug.BuildInfo{}, true, "devel"},
		{"not ok", settings("false"), false, "devel"},
		{"nil info", nil, true, "devel"},
	} {
		if got := BuildOf(tc.info, tc.ok); got != tc.want {
			t.Errorf("%s: BuildOf = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestThisBuildIsNeverEmpty(t *testing.T) {
	if ThisBuild() == "" {
		t.Error("ThisBuild is empty")
	}
}
