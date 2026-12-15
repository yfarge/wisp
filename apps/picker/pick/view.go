package pick

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"wisp/lib/wire"
)

var (
	dim    = lipgloss.NewStyle().Foreground(lipgloss.Color("242"))
	bold   = lipgloss.NewStyle().Bold(true)
	selBg  = lipgloss.NewStyle().Background(lipgloss.Color("237"))
	softBg = lipgloss.NewStyle().Background(lipgloss.Color("235"))
	warn   = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	accent = lipgloss.NewStyle().Foreground(lipgloss.Color("212")).Bold(true)
)

var statusColour = map[string]lipgloss.Color{
	wire.StatusNeedsYou: "203", wire.StatusDone: "78", wire.StatusWorking: "221", wire.StatusIdle: "245", wire.StatusNone: "240",
}

func statusStyle(s string) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(statusColour[s])
}

// icon is the list's glyph for a status: the agent's glyph wispd gives;
// working, idle and no session get circles.
func icon(s, glyph string) string {
	g := glyph
	switch s {
	case wire.StatusWorking:
		g = "◐"
	case wire.StatusIdle:
		g = "○"
	case wire.StatusNone:
		g = "·"
	}
	return statusStyle(s).Render(g)
}

func describe(s string) string {
	if s == wire.StatusNeedsYou {
		return "needs you"
	}
	return s
}

func (m *Model) View() string {
	if m.w == 0 {
		return ""
	}
	body := m.h - 1
	var main string
	switch {
	case m.help:
		main = helpText()
	case m.w < 60:
		main = m.viewList(m.w, body)
	default:
		lw := m.listWidth()
		sep := dim.Render(strings.TrimSuffix(strings.Repeat("│\n", body), "\n"))
		main = lipgloss.JoinHorizontal(lipgloss.Top, m.viewList(lw, body), " ", sep, " ", m.viewDetail(m.w-lw-3, body))
	}
	main = lipgloss.NewStyle().Height(body).MaxHeight(body).Render(main)
	return main + "\n" + m.bottomLine()
}

// listWidth is the task list's width beside the detail pane: wide enough for
// the longest name and outcome in it, so they aren't cut, but never under its
// usual width or over half the screen, which the detail pane keeps.
func (m *Model) listWidth() int {
	lw := min(46, max(30, m.w*2/7))
	need := 0
	for _, r := range m.rows() {
		if r.it == nil {
			continue
		}
		need = max(need, lipgloss.Width(r.it.Name+hint(r.parent))+9) // icon, name, parent, age
		if text, _ := aboutOrFallback(r.it); text != "" {
			need = max(need, lipgloss.Width(oneLine(text))+4) // indent, outcome
		}
	}
	return max(lw, min(need, m.w/2))
}

func (m *Model) viewList(lw, h int) string {
	now := m.opt.Now()
	rows := m.rows()
	sel := m.selIndex(rows)
	var lines []string
	cursor := 0
	if m.filter != "" && !m.typing {
		lines = append(lines, " "+accent.Render("/ "+m.filter), "")
	}
	// Before the first list there is nothing to say (Decision 20).
	if len(rows) == 0 && m.loaded {
		msg := "No tasks yet. c creates one."
		if m.filter != "" {
			msg = "Nothing matches \"" + m.filter + "\"."
		}
		lines = append(lines, dim.Render(" "+msg))
	}
	for i, r := range rows {
		var line, second string
		switch {
		case r.header != "":
			if i > 0 {
				lines = append(lines, "")
			}
			line = " " + r.style.Render(r.header)
		case r.more > 0:
			line = dim.Render(fmt.Sprintf(" ─ %d more (. to show)", r.more))
		default:
			it := r.it
			ico := icon(attention(it), headGlyph(it))
			if it.Archived {
				ico = dim.Render("▫")
			}
			name := it.Name
			if j := strings.Index(name, "/"); j >= 0 {
				name = dim.Render(name[:j+1]) + name[j+1:]
			}
			when := ago(it.Since, now)
			if it.Dormant && !it.Archived {
				when = "☾" + when
			}
			// The age is padded before it's styled, so colour codes can't
			// shift its column.
			line = fmt.Sprintf(" %s %s %s", ico, nameAndHint(name, r.parent, lw-9), dim.Render(fmt.Sprintf("%4s", when)))
			// The outcome (or, with none, the first agent's title) is a
			// second line under the name, so a long name doesn't crowd
			// it out. A row with neither stays one line. An unfinished
			// run, then a done mark, takes the outcome's place.
			if it.Run.State != "" {
				second = "   " + warn.Render(trunc("⚠ "+it.Run.Workflow+" "+it.Run.State, lw-4))
			} else if it.DoneReason != "" {
				second = "   " + accent.Render(trunc(oneLine("ready to remove: "+it.DoneReason), lw-4))
			} else if text, dimmed := aboutOrFallback(it); text != "" {
				text = trunc(oneLine(text), lw-4)
				if dimmed {
					text = dim.Render(text)
				}
				second = "   " + text
			}
		}
		if i == sel {
			hl := selBg
			if m.inAgents {
				hl = softBg
			}
			line = highlight(hl, line, lw)
			if second != "" {
				second = highlight(hl, second, lw)
			}
			// The cursor is the row's last line, so crop keeps both in view.
			cursor = len(lines)
			if second != "" {
				cursor++
			}
		}
		lines = append(lines, line)
		if second != "" {
			lines = append(lines, second)
		}
	}
	if m.config != "" && h > 0 {
		// A config.toml wispd couldn't reload: doctor's words, above the
		// filter line, taking a line from the rows.
		text := "config.toml: " + oneLine(m.config) + " (wispd's chores keep the previous one; commands fail until it's fixed)"
		return lipgloss.NewStyle().Width(lw).Render(warn.Render(trunc(" "+text, lw)) + "\n" + crop(lines, cursor, h-1))
	}
	return lipgloss.NewStyle().Width(lw).Render(crop(lines, cursor, h))
}

// hint is what a sub task's row shows after its name: its live parent's
// name, "  ↳ P", or nothing with none.
func hint(parent string) string {
	if parent == "" {
		return ""
	}
	return "  ↳ " + parent
}

// nameAndHint is a row's name and its parent hint, dimmed, padded or cut to
// n columns so the age after them keeps its column. The hint is cut first,
// then the name. A cut hint keeps a letter of the parent's name at least,
// or is left out, so a cut never leaves "  ↳…".
func nameAndHint(name, parent string, n int) string {
	h := hint(parent)
	room := n - lipgloss.Width(name)
	if h == "" || (room < lipgloss.Width(h) && room < lipgloss.Width("  ↳ x…")) {
		return pad(name, n)
	}
	return pad(name+dim.Render(trunc(h, room)), n)
}

func (m *Model) viewDetail(rw, h int) string {
	now := m.opt.Now()
	wrap := func(s string, indent, maxLines int, style lipgloss.Style) []string {
		txt := lipgloss.NewStyle().Width(rw - indent).Render(oneLine(s))
		ls := strings.Split(txt, "\n")
		if len(ls) > maxLines {
			ls = ls[:maxLines]
			ls[maxLines-1] = trunc(strings.TrimRight(ls[maxLines-1], " ")+" …", rw-indent)
		}
		for i := range ls {
			ls[i] = strings.Repeat(" ", indent) + style.Render(strings.TrimRight(ls[i], " "))
		}
		return ls
	}

	var r []string
	cursor := 0
	it := m.Selected()
	switch {
	case m.sel == moreRow:
		r = append(r, dim.Render("Enter or . shows tasks with no session, and archived ones."))
	case it == nil:
	default:
		s := attention(it)
		head := bold.Render(it.Name) + "  "
		switch {
		case it.Archived:
			head += dim.Render("archived")
		case !it.Live:
			head += dim.Render("no session")
		default:
			head += statusStyle(s).Render(strings.TrimSpace(headGlyph(it) + " " + describe(s)))
		}
		if it.Dormant && !it.Archived {
			head += dim.Render("  ☾ dormant")
		}
		r = append(r, head)
		if it.DoneReason != "" {
			r = append(r, accent.Render(trunc(oneLine("ready to remove: "+it.DoneReason), rw-len(" · "+ago(it.DoneAt, now))))+dim.Render(" · "+ago(it.DoneAt, now)))
		}
		if run := it.Run; run.State != "" {
			// info's run row, wrapped under its label to three lines at
			// most. The command that shows the run comes before the
			// reason, so a long reason can't cut it.
			text := run.Workflow + " " + run.State + " at " + run.Activity + " (wisp workflow show " + run.DisplayID + ")"
			if run.Reason != "" {
				text += ": " + oneLine(run.Reason)
			}
			ls := wrap(text, 11, 3, warn)
			ls[0] = dim.Render(pad("run", 10)) + " " + strings.TrimLeft(ls[0], " ")
			r = append(r, ls...)
		}
		for _, repo := range it.Repos {
			line := dim.Render(pad(repo.Repo, 10)) + " " + trunc(repo.Branch, rw-26)
			// Each repo's own setup: a task's repos set up separately.
			setup := repo.Setup
			switch {
			case repo.Gone:
				line += "  " + statusStyle(wire.StatusNeedsYou).Render("worktree gone")
			case setup.Running:
				line += "  " + dim.Render("setup running")
			case setup.Failed:
				line += "  " + statusStyle(wire.StatusNeedsYou).Render("setup failed")
			case setup.Stale:
				line += "  " + warn.Render("setup stale")
			}
			r = append(r, line)
		}
		as := m.agents()
		if m.agentFilter != "" && !m.typingAgents {
			r = append(r, "", accent.Render("/ "+m.agentFilter))
		}
		switch {
		case m.agentFilter != "" && len(as) == 0:
			r = append(r, "", dim.Render("No agent here matches \""+m.agentFilter+"\"."))
		case !canStart(it):
			r = append(r, "", dim.Render("Its worktree is gone, so it can't start. x removes it."))
		case it.Archived:
			r = append(r, "", dim.Render("Archived. Enter resumes it."))
		case !it.Live:
			r = append(r, "", dim.Render("No session. Enter starts it."))
		case len(it.Agents) == 0:
			r = append(r, "", dim.Render("No agent running here."))
		}
		for i, a := range as {
			r = append(r, "")
			chosen := m.inAgents && i == m.agentSel
			if chosen {
				cursor = len(r)
			}
			title, window := a.Title, "  "+a.Window
			if title == "" {
				title, window = a.Window, ""
			}
			as := a.Status
			when := describe(as) + " " + ago(a.Since, now)
			if as == wire.StatusNeedsYou {
				when = "waiting " + ago(a.Since, now)
			}
			marker := "  "
			if chosen {
				marker = "▶ "
			}
			line := marker + icon(as, a.Glyph) + " " + bold.Render(trunc(title, rw-len(when)-len(window)-8)) + dim.Render(window)
			line += strings.Repeat(" ", max(1, rw-lipgloss.Width(line)-len(when))) + statusStyle(as).Render(when)
			if chosen {
				line = highlight(selBg, line, rw)
			}
			r = append(r, line)
			if as == wire.StatusNeedsYou && a.Reason != "" {
				r = append(r, "    "+statusStyle(as).Render("→ "+a.Reason))
			}
			switch {
			case a.Recap != "":
				r = append(r, dim.Render("    ※ recap · "+ago(a.RecapAt, now)))
				r = append(r, wrap(a.Recap, 4, 3, lipgloss.NewStyle())...)
			default:
				if a.LastPrompt != "" {
					r = append(r, wrap("you: "+a.LastPrompt, 4, 1, dim)...)
				}
				if a.LastReply != "" {
					r = append(r, wrap(a.LastReply, 4, 3, lipgloss.NewStyle())...)
				}
			}
			if chosen {
				cursor = min(len(r)-1, cursor+3)
			}
		}
	}
	return lipgloss.NewStyle().Width(rw).Render(crop(r, cursor, h))
}

// bottomLine is the one line of keys for where the focus is, or a prompt,
// confirm or message while there is one. Hints drop from the right of the
// left group when it's narrow; "? keys · esc …" always stays.
func (m *Model) bottomLine() string {
	switch {
	case m.confirm != nil:
		branch := "the branch stays"
		if n := m.confirmUnpushed; n > 0 {
			branch = fmt.Sprintf("the branch stays, with %d unpushed %s", n, plural(n, "commit", "commits"))
		}
		head, tail := " remove "+m.confirm.Name+"?", " its worktree and session go; "+branch+"  [y/N]"
		// The reason is cut first, so [y/N] stays in view; with no room
		// for any of it, it goes.
		if room := m.w - lipgloss.Width(head+" ready: ;"+tail); m.confirm.DoneReason != "" && room > 1 {
			head += " ready: " + trunc(oneLine(m.confirm.DoneReason), room) + ";"
		}
		return trunc(warn.Render(head+tail), m.w)
	case m.creating != nil:
		return trunc(dim.Render(" new task in "+m.creating.Repos[0].Repo+": ")+m.name+"█", m.w)
	case m.typingAgents:
		return trunc(dim.Render(" filter agents: ")+m.agentFilter+"█", m.w)
	case m.typing:
		return trunc(dim.Render(" filter tasks: ")+m.filter+"█", m.w)
	case m.toast != "" && m.opt.Now().Sub(m.toastAt) < 4*time.Second:
		return trunc(" "+bold.Render(m.toast), m.w)
	case m.problem != "":
		return trunc(" "+warn.Render(m.problem), m.w)
	}

	var keys []string
	esc := "esc back"
	switch {
	case m.help:
	case m.inAgents:
		keys = []string{"enter switch to agent", "j/k choose", "/ filter agents", "← back"}
		if m.agentFilter != "" {
			esc = "esc clear filter"
		}
	default:
		it := m.Selected()
		switch {
		case m.sel == moreRow:
			keys = append(keys, "enter show all")
		case it == nil:
		case !canStart(it):
			keys = append(keys, "x remove")
		case it.Archived:
			keys = append(keys, "enter resume")
		case !it.Live:
			keys = append(keys, "enter start")
		default:
			keys = append(keys, "enter switch")
		}
		if it != nil {
			if canRerunSetup(it) && needsSetup(it) {
				keys = append(keys, "s rerun setup")
			}
			if len(it.Agents) > 0 {
				keys = append(keys, "→ agents")
			}
		}
		keys = append(keys, "n next waiting", "/ filter")
		if m.showAll {
			keys = append(keys, ". hide sessionless")
		} else {
			keys = append(keys, ". show all")
		}
		if m.filter != "" {
			esc = "esc clear filter"
		}
	}
	render := func(ks []string) string {
		out := make([]string, len(ks))
		for i, k := range ks {
			key, label, _ := strings.Cut(k, " ")
			out[i] = key + " " + dim.Render(label)
		}
		return strings.Join(out, dim.Render(" · "))
	}
	right := render([]string{"? keys", esc})
	if m.help {
		right = render([]string{"? close", esc})
	}
	left := render(keys)
	for len(keys) > 0 && lipgloss.Width(left)+lipgloss.Width(right)+4 > m.w {
		keys = keys[:len(keys)-1]
		left = render(keys)
	}
	gap := max(2, m.w-lipgloss.Width(left)-lipgloss.Width(right)-2)
	return trunc(" "+left+strings.Repeat(" ", gap)+right, m.w)
}

// headGlyph is a task's glyph: its first agent's, the most urgent, when
// it is live; none otherwise.
func headGlyph(it *wire.Task) string {
	if !it.Live || len(it.Agents) == 0 {
		return ""
	}
	return it.Agents[0].Glyph
}

// needsSetup reports whether any of the item's repos wants its setup
// rerun: it failed, died or went stale, and isn't running (Decision 13).
func needsSetup(it *wire.Task) bool {
	for _, r := range it.Repos {
		if r.Setup.Rerun {
			return true
		}
	}
	return false
}

// aboutOrFallback is the text the list shows after a task's name: its
// outcome line, or with none the first agent's conversation title, dimmed.
func aboutOrFallback(it *wire.Task) (text string, dimmed bool) {
	return it.Line, it.LineIsTitle
}

func helpText() string {
	return bold.Render("Keys") + `

  ` + bold.Render("In the list") + `
  enter         switch to the session · start one with no session · resume an archived one
  → l tab       move into the selected task's agents
  j k           move                 g G  top, bottom
  n             the task that has needed you longest
  /             filter tasks        esc clears it
  .             show tasks with no session, and archived ones

  ` + bold.Render("In the agents") + `
  enter         switch to that agent's window
  j k           choose               /   filter these agents
  ← h tab esc   back to the list     (esc clears a filter first)

  ` + bold.Render("On the selected task") + `
  s             run setup again      c   create a task in its repo
  a             archive: stop it, keep everything, hide it
  x             remove (refuses to lose work)

  ` + bold.Render("Anywhere") + `
  ?             close this           esc q   back to where you were
`
}

// highlight pads s to w and lights it with bg's background. Each coloured
// part of s ends in a reset, which ends the background too, so the
// background is set again after every one.
func highlight(bg lipgloss.Style, s string, w int) string {
	on, _, _ := strings.Cut(bg.Render("x"), "x") // no colour, no code
	s = pad(s, w)
	if on != "" {
		s = strings.ReplaceAll(s, "\x1b[0m", "\x1b[0m"+on)
	}
	return bg.Render(s)
}

// crop keeps the cursor line in view.
func crop(lines []string, cursor, h int) string {
	if h <= 0 {
		return ""
	}
	start := 0
	if cursor >= h {
		start = cursor - h + 1
	}
	end := min(len(lines), start+h)
	out := append([]string(nil), lines[start:end]...)
	for len(out) < h {
		out = append(out, "")
	}
	return strings.Join(out, "\n")
}
