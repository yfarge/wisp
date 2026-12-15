package testkit

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

var (
	buildOnce sync.Once
	wispBin   string
	buildErr  error
)

// Wisp is the test build of wisp (-tags wisptest, -buildvcs=false), built
// once per test binary into a folder of its own, which Main removes.
func Wisp(t testing.TB) string {
	t.Helper()
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "wisp-bin-")
		if err != nil {
			buildErr = err
			return
		}
		// The path wisp's processes report (os.Executable resolves
		// /var to /private/var), so WaitForDetached can find them.
		dir, _ = filepath.EvalSymlinks(dir)
		wispBin = filepath.Join(dir, "wisp")
		// The test build: WISP_FAIL_ACTIVITY's failpoints, and the
		// test/steps workflow with its _test-run command. Without VCS
		// stamping it reports build devel, as the test binary does, so the
		// two see no skew.
		out, err := exec.Command("go", "build", "-buildvcs=false", "-tags", "wisptest", "-o", wispBin, "wisp").CombinedOutput()
		if err != nil {
			buildErr = fmt.Errorf("go build: %v\n%s", err, out)
		}
	})
	if buildErr != nil {
		t.Fatal(buildErr)
	}
	return wispBin
}
