package task_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"wisp/lib/common/stdio"
	"wisp/lib/domain-task/task"
)

// What RemoveFolder leaves, it says on the run's stderr.
func TestRemoveFolderSaysWhatItLeftOnTheRunsStderr(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "feat-x")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	ctx := stdio.WithOutput(asUser, &out, &errOut)
	if err := task.RemoveFolder(ctx, newTaskID(), outside, root, nil); err != nil {
		t.Fatal(err)
	}
	if want := "wisp: left " + outside + " in place: it's outside " + root + "\n"; errOut.String() != want || out.Len() != 0 {
		t.Errorf("stdout %q, stderr %q; want stderr %q", out.String(), errOut.String(), want)
	}
}
