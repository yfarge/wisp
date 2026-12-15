package command

import (
	"context"
	"flag"
	"fmt"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"wisp/lib/client"
	"wisp/lib/testkit"
)

var updatePicker = flag.Bool("update-picker", false, "write testdata/picker.golden from this build: only in a Decision's commit")

const pickerGolden = "testdata/picker.golden"

// The picker's frames are drawn at this size.
const pickerWidth, pickerHeight = 160, 50

// pickerFrames draws the picker as RunPick builds it, in this process
// against the sandbox's wispd and tmux server: its first frame, the frame
// after . shows every task, then a frame with each row selected in turn.
// Each frame's case is named "<label>: …". The sandbox's wispd is started
// again with its clock at fixNow (WISP_TEST_NOW), so the items it
// assembles are the ones drawn at fixNow.
func pickerFrames(t *testing.T, s *sandbox, fixNow time.Time, label string) []string {
	t.Helper()
	t.Setenv("WISP_TMUX_SOCKET", s.Sock)
	t.Setenv("HOME", s.Home)
	t.Setenv("XDG_STATE_HOME", s.Path("state"))
	// The frames are text: no colour, whatever the terminal.
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.Ascii)
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })

	s.RestartWispd("WISP_TEST_NOW=" + fixNow.Format(time.RFC3339))
	r, err := client.DefaultReach()
	if err != nil {
		t.Fatal(err)
	}
	c, err := r.Ensure(context.Background(), "picker")
	if err != nil {
		t.Fatal(err)
	}
	// No age may come from created_at, which is fixed: it would grow by a
	// day each day. A task's since is its newest worktree's created_at
	// only when it has no agent, and none of its worktrees has activity or
	// a commit. The test reads the tasks itself to check; the picker
	// doesn't.
	tasks, err := c.Tasks(context.Background(), client.ReadBudget)
	if err != nil {
		t.Fatal(err)
	}
	items := tasks.Tasks
	for _, it := range items {
		var created time.Time
		for _, r := range it.Repos {
			if r.Created.After(created) {
				created = r.Created
			}
		}
		if len(it.Repos) > 0 && len(it.Agents) == 0 && it.Since.Equal(created) {
			t.Fatalf("%s's age comes from its created_at", it.Name)
		}
	}

	m := pickerWithFirstList(t, c, r.Paths, func() time.Time { return fixNow })
	m.Update(tea.WindowSizeMsg{Width: pickerWidth, Height: pickerHeight})
	var frames []string
	// A frame is a case whose command names the keys pressed so far, and
	// whose stdout is what the picker shows. Frames reuse the exits format,
	// so each prints exit 0: no process exits, and the 0 only fills it.
	frame := func(name, keys string) {
		command := fmt.Sprintf("$ wisp pick   [%d×%d, keys: %s]", pickerWidth, pickerHeight, keys)
		frames = append(frames, s.CaseText(label+": "+name, command, 0, m.View(), ""))
	}
	frame("first frame", "none")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(".")})
	frame("show all, "+m.Selected().Name+" selected", ".")
	// Each down moves to the next row, until the last; a picker that
	// wrapped would go on forever.
	for downs := 1; ; downs++ {
		if downs > len(items) {
			t.Fatalf("the selection still moves after %d downs, with %d tasks", downs-1, len(items))
		}
		was := m.Selected()
		m.Update(tea.KeyMsg{Type: tea.KeyDown})
		if m.Selected() == was {
			break
		}
		frame(m.Selected().Name+" selected", fmt.Sprintf(". down×%d", downs))
	}
	return frames
}

func TestPickerMatchesTheGoldenFile(t *testing.T) {
	s := &sandbox{testkit.ReadSandbox(t)}
	fixNow := testkit.ReadsFixture(t, s.Sandbox)
	got := pickerFrames(t, s, fixNow, "picker")

	second := &sandbox{testkit.ReadSandbox(t)}
	secondNow := testkit.RunsFixture(t, second.Sandbox)
	got = append(got, pickerFrames(t, second, secondNow, "runs: picker")...)
	testkit.MatchGolden(t, pickerGolden, *updatePicker, got)
}
