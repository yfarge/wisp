package pick

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-status/status"
)

// withColour turns colour on for one test: under go test lipgloss sees no
// terminal and drops every colour, highlights included.
func withColour(t *testing.T) {
	t.Helper()
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(old) })
}

// unlit gives the columns of line, up to w, drawn without background bg (a
// 256-colour number). It follows SGR codes: 48;5;N sets the background, 49
// or a reset clears it.
func unlit(line string, bg, w int) []int {
	var gaps []int
	on, col := false, 0
	for i := 0; i < len(line) && col < w; {
		if strings.HasPrefix(line[i:], "\x1b[") {
			end := strings.IndexByte(line[i:], 'm')
			if end < 0 {
				break
			}
			ps := strings.Split(line[i+2:i+end], ";")
			for j := 0; j < len(ps); j++ {
				switch ps[j] {
				case "", "0", "49":
					on = false
				case "38", "48":
					if j+2 < len(ps) && ps[j+1] == "5" {
						if ps[j] == "48" {
							n, _ := strconv.Atoi(ps[j+2])
							on = n == bg
						}
						j += 2
					}
				}
			}
			i += end + 1
			continue
		}
		cluster, _, width, _ := ansi.FirstGraphemeCluster(line[i:], -1)
		if !on {
			gaps = append(gaps, col)
		}
		col += max(width, 1)
		i += len(cluster)
	}
	for ; col < w; col++ { // short of the width: the rest isn't lit either
		gaps = append(gaps, col)
	}
	return gaps
}

func rawLineWith(s, text string) string {
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(ansi.Strip(l), text) {
			return l
		}
	}
	return ""
}

// The selected row is lit across its whole width, on both lines: through
// the coloured status circle, the dimmed age and the dimmed outcome. Each
// of those ends with a reset, which used to end the highlight with it.
func TestTheSelectedRowIsHighlightedAcrossItsWholeWidth(t *testing.T) {
	withColour(t)
	sel := item("backend/feat", true, agent("1", status.Idle, 9*time.Minute))
	other := item("backend/other", true, agent("2", status.Idle, time.Hour))
	other.Outcome = "something else"
	settle(&other)
	m, _ := newModel(t, []view.Item{sel, other})
	const lw = 34
	list := m.viewList(lw, 29)
	for _, text := range []string{"feat", "title 1"} {
		l := rawLineWith(list, text)
		if l == "" {
			t.Fatalf("no line with %q in:\n%s", text, ansi.Strip(list))
		}
		if gaps := unlit(l, 237, lw); len(gaps) > 0 {
			t.Errorf("the selected row's line with %q isn't highlighted at columns %v: %q", text, gaps, l)
		}
	}
	if l := rawLineWith(list, "other"); len(unlit(l, 237, lw)) < lw {
		t.Errorf("a row that isn't selected is highlighted: %q", l)
	}
}

// So is the agent chosen in the right-hand pane, through its coloured
// status and the dimmed window name.
func TestTheChosenAgentIsHighlightedAcrossItsWholeWidth(t *testing.T) {
	withColour(t)
	m, _ := newModel(t, []view.Item{item("backend/feat", true, agent("1", status.Working, time.Minute))})
	press(m, "l")
	const rw = 60
	l := rawLineWith(m.viewDetail(rw, 29), "▶")
	if l == "" {
		t.Fatal("no chosen agent in the detail pane")
	}
	if gaps := unlit(l, 237, rw); len(gaps) > 0 {
		t.Errorf("the chosen agent isn't highlighted at columns %v: %q", gaps, l)
	}
}
