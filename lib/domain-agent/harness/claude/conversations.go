package claude

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// LinkConversations links each conversation's project folder, for a
// conversation started inside oldFolder, under the name Claude Code gives
// the same place inside newFolder: Claude finds a conversation by the
// folder it started in, so resume still finds it after the move. A link
// already there is left as it is. A link it can't make doesn't stop the
// others; its error names each, a line each, for the caller to warn of.
func LinkConversations(transcripts []string, oldFolder, newFolder string) error {
	var failed []error
	for _, t := range transcripts {
		link, target, ok := projectLink(t, oldFolder, newFolder)
		if !ok {
			continue
		}
		if _, err := os.Lstat(link); err == nil {
			continue
		}
		if err := os.Symlink(filepath.Base(target), link); err != nil {
			failed = append(failed, fmt.Errorf("linking Claude's conversations in %s: %v", target, err))
		}
	}
	return errors.Join(failed...)
}

// WarnLinks warns on out of each link LinkConversations couldn't make,
// its error's lines, a line each; of nothing for nil.
func WarnLinks(out io.Writer, err error) {
	if err == nil {
		return
	}
	for line := range strings.SplitSeq(err.Error(), "\n") {
		fmt.Fprintf(out, "wisp: warning: %s\n", line)
	}
}

// notAlnum is what Claude Code turns into - when naming a directory's
// project folder under ~/.claude/projects.
var notAlnum = regexp.MustCompile(`[^a-zA-Z0-9]`)

// ProjectFolderName is how Claude Code names a directory's project folder
// under ~/.claude/projects: anything but a letter or digit becomes -.
func ProjectFolderName(dir string) string { return notAlnum.ReplaceAllString(dir, "-") }

// projectLink is the project folder a conversation started inside
// oldFolder needs after the move (link), and the folder it points to
// (target). ok is false for a conversation started elsewhere.
func projectLink(transcriptPath, oldFolder, newFolder string) (link, target string, ok bool) {
	target = filepath.Dir(transcriptPath)
	name, prefix := filepath.Base(target), ProjectFolderName(oldFolder)
	rest, found := strings.CutPrefix(name, prefix)
	if !found || (rest != "" && !strings.HasPrefix(rest, "-")) {
		return "", "", false
	}
	return filepath.Join(filepath.Dir(target), ProjectFolderName(newFolder)+rest), target, true
}
