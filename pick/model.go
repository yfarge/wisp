// Package pick is wisp pick, the task picker on prefix + s: tasks
// in status sections on the left, the selected one's agents on the right.
// It draws the view.Items each Feed brings (Options.Feed: wisp pick's
// follows wispd's watch), and the problem and config error it says; it
// reads nothing itself. Its rows stay until the next list replaces them.
package pick

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-status/status"
)

// Actions are what the picker does to the world. The real ones drive tmux
// and run wisp; tests record the calls. The item they're given stays
// valid after the next list, which replaces the picker's items rather
// than changing them.
type Actions interface {
	// Start starts the item's session when it isn't running, resuming it
	// when archived, without going there.
	Start(it *view.Item) error
	// Switch goes to the item's running session, or to one of its panes.
	Switch(it *view.Item, tmuxPane string) error
	// Leave goes back to where you were; err says there's nowhere to go.
	Leave() error
	Remove(it *view.Item) error
	// Archive stops the session and hides the task; Enter resumes it.
	Archive(it *view.Item) error
	Rerun(it *view.Item) error
	// Create makes a task called name with from's repo, or adds the repo to it.
	Create(from *view.Item, name string) error
	// Unsaved counts uncommitted changes and unpushed commits; err says
	// git couldn't.
	Unsaved(it *view.Item) (dirty, unpushed int, err error)
}

// Refusal is an Unsaved error that says why removing would lose work git
// could count but no branch keeps, such as commits on a detached HEAD. It
// reads after the item's name: "has 2 commits on a detached HEAD".
type Refusal string

func (r Refusal) Error() string { return string(r) }

// Feed is what the picker is told about the tasks.
type Feed struct {
	List    *List  // a new list; nil when this only says Problem or Restart
	Problem string // replaces the bottom line's problem; "" clears it. A Restart-only Feed leaves it
	Restart bool   // wispd runs another build: restart once nothing is in flight
}

// List is the tasks, as wispd's watch last gave them.
type List struct {
	Items  []view.Item // in Assemble's order
	Config string      // why config.toml doesn't decode; "" when it does
}

// restartOnly reports whether f says nothing but Restart, so it leaves
// the problem the picker shows.
func (f Feed) restartOnly() bool { return f.Restart && f.List == nil && f.Problem == "" }

// Options configure a picker.
type Options struct {
	// Serve keeps the picker running in the _wisp session: leaving switches
	// the client back instead of quitting.
	Serve   bool
	Actions Actions
	// Feed brings each list, and what's wrong while none comes. nil: the
	// rows come only from SetItems (tests).
	Feed <-chan Feed
	// From is the session the picker was opened from (prefix + s records
	// it), selected when the picker opens; nil or "" selects the first row.
	From func() string
	// Restart reports that a newer wisp is on disk; checked each tick.
	Restart func() bool
	Now     func() time.Time
}

// Model is the picker.
type Model struct {
	opt    Options
	items  []view.Item // the picker's own copy of the last list
	loaded bool        // a list came (or SetItems was called)

	// problem is what's wrong while wispd can't give a list, or why its
	// last read failed; config why config.toml doesn't decode. Both come
	// with the feed, and stay until it says otherwise.
	problem, config string

	sel     string // the selected row: an item's task id, or moreRow
	showAll bool   // show items with no session and archived ones
	// want is From's session when prefix + s found no row for it: the
	// first list that has its row selects it, unless you moved first.
	want string

	filter, agentFilter  string
	typing, typingAgents bool
	inAgents             bool
	agentSel             int
	help                 bool
	confirm              *view.Item // remove, waiting for y
	confirmUnpushed      int
	creating             *view.Item // create, typing a name
	name                 string
	toast                string
	toastAt              time.Time
	w, h                 int
	restart              bool
	// restarting says a restart waits for the actions in flight.
	restarting bool
	// moves counts where you've asked to go (Enter, Esc, prefix + s), so
	// a session that finishes starting after you've moved on doesn't pull
	// you into it.
	moves int
	// inFlight counts the actions running in the background (each ends
	// with a doneMsg or startedMsg); a restart waits for them.
	inFlight int
}

const moreRow = "\x00more"

// New makes a picker.
func New(opt Options) *Model {
	if opt.Now == nil {
		opt.Now = time.Now
	}
	return &Model{opt: opt}
}

// Restart reports that the picker quit so a newer wisp can replace it.
func (m *Model) Restart() bool { return m.restart }

// SetItems replaces the items, keeping the selection on the same task's
// row. It keeps a copy in a new slice, so an item handed to an action
// earlier keeps what it held. A task with no worktree has no row, as in
// wisp list (Decision 6).
func (m *Model) SetItems(items []view.Item) {
	m.items = slices.DeleteFunc(slices.Clone(items), func(it view.Item) bool { return len(it.Repos) == 0 })
	m.loaded = true
	if id := m.idOf(m.want); id != "" {
		m.sel, m.want = id, ""
	}
	m.fixSelection()
}

// tickMsg redraws: ages and the toast's 4 s are drawn on the picker's
// clock. Each also checks Options.Restart.
type tickMsg struct{}

type doneMsg struct {
	text string
	err  error
	quit bool // a switch in a picker that isn't serving
}

// startedMsg is a session started by Enter, to switch to now unless you
// moved on meanwhile (moves changed).
type startedMsg struct {
	it    *view.Item
	pane  string
	moves int
	err   error
}

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return tickMsg{} })
}

// Init starts the tick, and waits for the feed's first Feed.
func (m *Model) Init() tea.Cmd {
	return tea.Batch(tick(), m.wait())
}

// wait is the command that waits for the next Feed; nil with no feed.
// Only Init and a handled Feed return it, so one waits at a time.
func (m *Model) wait() tea.Cmd {
	feed := m.opt.Feed
	if feed == nil {
		return nil
	}
	return func() tea.Msg {
		f, ok := <-feed
		if !ok {
			return nil
		}
		return f
	}
}

// take applies a Feed: its list replaces the rows, keeping the selection,
// and its problem the bottom line's; a Restart restarts once nothing is
// in flight.
func (m *Model) take(f Feed) tea.Cmd {
	if f.List != nil {
		m.SetItems(f.List.Items)
		m.config = f.List.Config
	}
	if !f.restartOnly() {
		m.problem = strings.ReplaceAll(strings.TrimSpace(f.Problem), "\n", "; ")
	}
	if f.Restart {
		m.restarting = true
	}
	if quit := m.restartNow(); quit != nil {
		return quit
	}
	return m.wait()
}

// restartNow quits so a newer wisp can replace the picker, when one waits
// and nothing is in flight: the restart replaces this process, which
// would cut off the wisp commands an action is running.
func (m *Model) restartNow() tea.Cmd {
	if !m.restarting || m.inFlight > 0 {
		return nil
	}
	m.restart = true
	return tea.Quit
}

// reset puts a serving picker back to a fresh list, as prefix + s opens
// it, from the rows it has: it asks wispd nothing. When From's session
// has no row yet, the first row is selected and From is kept in want.
func (m *Model) reset() {
	m.moves++
	m.sel, m.showAll, m.want = "", false, ""
	if m.opt.From != nil {
		from := m.opt.From()
		if m.sel = m.idOf(from); m.sel == "" {
			m.want = from
		}
	}
	m.filter, m.agentFilter, m.typing, m.typingAgents = "", "", false, false
	m.inAgents, m.agentSel, m.help, m.confirm, m.creating, m.toast = false, 0, false, nil, nil, ""
	m.fixSelection()
}

// idOf is the task id of the item whose session is session; "" for none.
func (m *Model) idOf(session string) string {
	for _, it := range m.items {
		if session != "" && it.Session == session {
			return it.ID
		}
	}
	return ""
}

// say shows a message for a few seconds, on one line: errors joined by
// newlines would push the list's top row off the screen.
func (m *Model) say(s string) {
	m.toast, m.toastAt = strings.ReplaceAll(strings.TrimSpace(s), "\n", "; "), m.opt.Now()
}

// row is a line of the list.
type row struct {
	header string
	style  lipgloss.Style
	more   int // the collapsed line: how many are hidden
	it     *view.Item
	parent string // its live parent's name, shown after its own; "" for none
}

func (r row) id() string {
	if r.more > 0 {
		return moreRow
	}
	if r.it != nil {
		return r.it.ID
	}
	return ""
}

// visible is the items the list filter lets through.
func (m *Model) visible() []*view.Item {
	q := strings.ToLower(m.filter)
	var out []*view.Item
	for i := range m.items {
		it := &m.items[i]
		hay := it.Name + " " + it.Outcome
		for _, r := range it.Repos {
			hay += " " + r.Branch
		}
		for _, a := range it.Agents {
			hay += " " + a.Title
		}
		if q == "" || strings.Contains(strings.ToLower(hay), q) {
			out = append(out, it)
		}
	}
	return out
}

// attention is the item's status as the list shows it: None with no
// session or archived.
func attention(it *view.Item) status.Status { return status.Status(it.Attention) }

var sectionNames = map[status.Status]string{
	status.NeedsYou: "NEEDS YOU", status.Done: "DONE", status.Working: "WORKING", status.Idle: "IDLE",
}

// liveParents maps each item whose parent is running, not archived, and
// also in items to that parent's name, which its row shows (Decision 12).
// A task that is its own parent names none.
func liveParents(items []*view.Item) map[*view.Item]string {
	byID := map[string]*view.Item{}
	for _, it := range items {
		if it.ID != "" && it.Live && !it.Archived {
			byID[it.ID] = it
		}
	}
	out := map[*view.Item]string{}
	for _, it := range items {
		if p := byID[it.ParentID]; p != nil && p != it {
			out[it] = p.Name
		}
	}
	return out
}

func (m *Model) rows() []row {
	items := m.visible()
	parents := liveParents(items)
	// Each item sits in its own status's section, in Assemble's order. One
	// with no session or archived is hidden until . shows it, but one with
	// an unfinished run: a parked remove, archive or migrate is there, and
	// needs you.
	sectionOf := func(it *view.Item) (section, title string, style lipgloss.Style, hide bool) {
		hide = it.Run.State == ""
		if it.Archived {
			return "archived", "ARCHIVED", dim.Bold(true), hide
		}
		s := attention(it)
		if s == status.None {
			return "none", "NO SESSION", dim.Bold(true), hide
		}
		return string(s), sectionNames[s], statusStyle(s).Bold(true), false
	}
	count := map[string]int{}
	hidden := 0
	for _, it := range items {
		section, _, _, hide := sectionOf(it)
		count[section]++
		if hide {
			hidden++
		}
	}
	var rows []row
	last := "-"
	for _, it := range items {
		section, title, style, hide := sectionOf(it)
		if hide && !m.showAll {
			continue
		}
		if section != last {
			last = section
			rows = append(rows, row{header: fmt.Sprintf("%s · %d", title, count[section]), style: style})
		}
		rows = append(rows, row{it: it, parent: parents[it]})
	}
	if hidden > 0 && !m.showAll {
		rows = append(rows, row{more: hidden})
	}
	return rows
}

// selIndex finds the selected row by its task id, so the cursor follows
// the task when rows reorder, or it is renamed.
func (m *Model) selIndex(rows []row) int {
	first := -1
	for i, r := range rows {
		if r.header != "" {
			continue
		}
		if first < 0 {
			first = i
		}
		if r.id() == m.sel {
			return i
		}
	}
	return first
}

func (m *Model) fixSelection() {
	rows := m.rows()
	if i := m.selIndex(rows); i >= 0 {
		m.sel = rows[i].id()
	} else {
		m.sel = ""
	}
	if n := len(m.agents()); m.agentSel >= n {
		m.agentSel = max(0, n-1)
	}
	if m.inAgents && len(agentsOrNil(m.Selected())) == 0 {
		m.inAgents = false
	}
}

func agentsOrNil(it *view.Item) []view.AgentRow {
	if it == nil {
		return nil
	}
	return it.Agents
}

// Selected is the selected item, nil on the collapsed line or when empty.
func (m *Model) Selected() *view.Item {
	rows := m.rows()
	if i := m.selIndex(rows); i >= 0 {
		return rows[i].it
	}
	return nil
}

// InAgents reports whether the focus is on the agents.
func (m *Model) InAgents() bool { return m.inAgents }

// agents is the selected item's agents, narrowed by the agent filter.
func (m *Model) agents() []*view.AgentRow {
	it := m.Selected()
	if it == nil {
		return nil
	}
	q := strings.ToLower(m.agentFilter)
	var out []*view.AgentRow
	for i := range it.Agents {
		a := &it.Agents[i]
		hay := strings.ToLower(strings.Join([]string{a.Title, a.Window, a.Reason, a.Recap, a.LastPrompt, a.LastReply}, " "))
		if q == "" || strings.Contains(hay, q) {
			out = append(out, a)
		}
	}
	return out
}

// SelectedAgent is the chosen agent while the focus is on the agents.
func (m *Model) SelectedAgent() *view.AgentRow {
	as := m.agents()
	if !m.inAgents || m.agentSel >= len(as) {
		return nil
	}
	return as[m.agentSel]
}

func (m *Model) move(d int) {
	rows := m.rows()
	i := m.selIndex(rows)
	if i < 0 {
		return
	}
	m.want = ""
	for j := i + d; j >= 0 && j < len(rows); j += d {
		if rows[j].header == "" {
			m.sel = rows[j].id()
			m.agentSel = 0
			return
		}
	}
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
	case Feed:
		return m, m.take(msg)
	case tickMsg:
		if m.opt.Restart != nil && m.opt.Restart() {
			m.restarting = true
		}
		if quit := m.restartNow(); quit != nil {
			return m, quit
		}
		return m, tick()
	case doneMsg:
		m.inFlight--
		if msg.err != nil {
			m.say(msg.err.Error())
		} else if msg.text != "" {
			m.say(msg.text)
		}
		if msg.quit {
			return m, tea.Quit
		}
		return m, m.restartNow()
	case startedMsg:
		m.inFlight--
		switch {
		case msg.err != nil:
			m.say(msg.err.Error())
		case msg.moves != m.moves:
			m.say("started " + msg.it.Name) // you've gone elsewhere since
		default:
			return m, m.switchCmd(msg.it, msg.pane)
		}
		return m, m.restartNow()
	case tea.KeyMsg:
		// A paste comes as one event holding all its text: with bracketed
		// paste it's marked, and its name is "[text]"; without, it's a
		// burst of runes. Either way it's text, never a shortcut. But keys
		// typed fast while the picker is busy arrive as a burst too: a
		// burst of nothing but j and k, outside a text field, is those
		// keys, which can't change anything but the selection.
		if msg.Type == tea.KeyRunes && (msg.Paste || len(msg.Runes) > 1) {
			if !msg.Paste && !m.typingText() && onlyMoves(msg.Runes) {
				for _, r := range msg.Runes {
					m.key(string(r))
				}
				return m, nil
			}
			m.paste(string(msg.Runes))
			return m, nil
		}
		return m.key(msg.String())
	}
	return m, nil
}

// typingText reports whether keys go into a text field: a filter or a new
// worktree's name.
func (m *Model) typingText() bool { return m.creating != nil || m.typing || m.typingAgents }

// onlyMoves reports whether every rune is j or k.
func onlyMoves(runes []rune) bool {
	for _, r := range runes {
		if r != 'j' && r != 'k' {
			return false
		}
	}
	return true
}

// paste adds pasted text, newlines and other control characters left out,
// to whatever is being typed: a filter or a new worktree's name.
// Elsewhere it does nothing.
func (m *Model) paste(text string) {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)
	switch {
	case m.creating != nil:
		m.name += text
	case m.typing:
		m.filter += text
		m.fixSelection()
	case m.typingAgents:
		m.agentFilter += text
		m.agentSel = 0
	}
}

func (m *Model) key(k string) (tea.Model, tea.Cmd) {
	// Serving: prefix + s sends F12 before showing the picker, and F11 when
	// pressed again from it.
	if m.opt.Serve {
		switch k {
		case "f12":
			m.reset()
			return m, nil
		case "f11":
			return m.leave()
		case "ctrl+c":
			return m, nil // kill the _wisp session to stop it
		}
	} else if k == "ctrl+c" {
		return m, tea.Quit
	}

	switch {
	case m.confirm != nil:
		it := m.confirm
		m.confirm = nil
		if k == "y" || k == "Y" {
			return m, m.run("removing "+it.Name, func() error { return m.opt.Actions.Remove(it) }, "removed "+it.Name)
		}
		m.say("not removed")
		return m, nil
	case m.creating != nil:
		return m.typeName(k)
	case m.typing:
		m.filter = edit(m.filter, k, &m.typing)
		m.fixSelection()
		return m, nil
	case m.typingAgents:
		m.agentFilter = edit(m.agentFilter, k, &m.typingAgents)
		m.agentSel = 0
		return m, nil
	case m.help:
		switch k {
		case "?", "esc", "q":
			m.help = false
		}
		return m, nil
	}

	if k == "?" {
		m.help = true
		return m, nil
	}
	if m.inAgents {
		return m.agentKey(k)
	}
	return m.listKey(k)
}

// edit applies a key to a filter or name being typed; Enter or Esc ends
// typing, and Esc also clears it.
func edit(s, k string, typing *bool) string {
	switch k {
	case "enter":
		*typing = false
	case "esc":
		*typing = false
		return ""
	case "backspace":
		if r := []rune(s); len(r) > 0 {
			return string(r[:len(r)-1])
		}
	case "ctrl+u":
		return ""
	default:
		if r := []rune(k); len(r) == 1 || k == " " {
			return s + k
		}
	}
	return s
}

func (m *Model) typeName(k string) (tea.Model, tea.Cmd) {
	from := m.creating
	typing := true
	if k == "esc" {
		m.creating, m.name = nil, ""
		return m, nil
	}
	m.name = edit(m.name, k, &typing)
	if typing {
		return m, nil
	}
	name := strings.TrimSpace(m.name)
	m.creating, m.name = nil, ""
	if name == "" {
		return m, nil
	}
	return m, m.run("creating "+name, func() error { return m.opt.Actions.Create(from, name) }, "")
}

// run does an action in the background with a message meanwhile.
func (m *Model) run(doing string, f func() error, done string) tea.Cmd {
	m.say(doing + "…")
	m.inFlight++
	return func() tea.Msg { return doneMsg{text: done, err: f()} }
}

// switchTo goes to an item, or one of its panes. One with no session is
// started first, which can take seconds (resume waits for its agents), so
// it says so meanwhile, and switches only if you haven't moved on.
func (m *Model) switchTo(it *view.Item, pane string) tea.Cmd {
	if !canStart(it) {
		m.say(it.Name + "'s worktree is gone, so it can't start; x removes it")
		return nil
	}
	m.moves++
	if it.Live && !it.Archived {
		return m.switchCmd(it, pane)
	}
	m.say("starting " + it.Name + "…")
	moves := m.moves
	m.inFlight++
	return func() tea.Msg {
		return startedMsg{it: it, pane: pane, moves: moves, err: m.opt.Actions.Start(it)}
	}
}

func (m *Model) switchCmd(it *view.Item, pane string) tea.Cmd {
	serve := m.opt.Serve
	m.inFlight++
	return func() tea.Msg {
		err := m.opt.Actions.Switch(it, pane)
		return doneMsg{err: err, quit: err == nil && !serve}
	}
}

func (m *Model) leave() (tea.Model, tea.Cmd) {
	m.moves++
	err := m.opt.Actions.Leave()
	if m.opt.Serve {
		if err != nil {
			m.say(err.Error())
		}
		return m, nil
	}
	return m, tea.Quit
}

func (m *Model) listKey(k string) (tea.Model, tea.Cmd) {
	it := m.Selected()
	switch k {
	case "j", "down", "ctrl+n":
		m.move(1)
	case "k", "up", "ctrl+p":
		m.move(-1)
	case "g", "home":
		m.sel, m.want = "", ""
		m.fixSelection()
	case "G", "end":
		m.want = ""
		rows := m.rows()
		for i := len(rows) - 1; i >= 0; i-- {
			if rows[i].header == "" {
				m.sel = rows[i].id()
				break
			}
		}
	case "enter":
		switch {
		case m.sel == moreRow:
			m.showAll = true
		case it != nil:
			return m, m.switchTo(it, "")
		}
	case "right", "l", "tab":
		if len(agentsOrNil(it)) > 0 {
			m.inAgents, m.agentSel, m.agentFilter = true, 0, ""
		}
	case "n":
		m.nextWaiting()
	case "/":
		m.typing = true
	case ".":
		m.showAll = !m.showAll
		m.fixSelection()
	case "s":
		switch {
		case it == nil:
		case !canRerunSetup(it):
			m.say("setup runs in " + it.Name + "'s session: enter starts it, and reruns setup that failed")
		default:
			return m, m.run("starting setup for "+it.Name, func() error { return m.opt.Actions.Rerun(it) }, "setup started for "+it.Name)
		}
	case "x":
		if it != nil {
			// Remove deletes the worktree but keeps the branch, so only
			// uncommitted changes would be lost.
			var why Refusal
			if dirty, unpushed, err := m.opt.Actions.Unsaved(it); errors.As(err, &why) {
				m.say(fmt.Sprintf("%s %s; not removing it", it.Name, why))
			} else if err != nil {
				m.say(fmt.Sprintf("couldn't check %s for unsaved work (%v); not removing it", it.Name, err))
			} else if dirty > 0 {
				m.say(fmt.Sprintf("%s has %d uncommitted %s; not removing it", it.Name, dirty, plural(dirty, "change", "changes")))
			} else {
				m.confirm, m.confirmUnpushed = it, unpushed
			}
		}
	case "c":
		if it != nil {
			m.creating, m.name = it, ""
		}
	case "a":
		if it != nil && !it.Archived {
			return m, m.run("archiving "+it.Name, func() error { return m.opt.Actions.Archive(it) }, "archived "+it.Name+"; enter resumes it")
		}
	case "esc":
		if m.filter != "" {
			m.filter = ""
			m.fixSelection()
			return m, nil
		}
		return m.leave()
	case "q":
		return m.leave()
	}
	return m, nil
}

// canStart reports whether Enter can go to the item: a running session
// can, and one that isn't can be started unless a worktree is gone
// (resume refuses then).
func canStart(it *view.Item) bool { return (it.Live && !it.Archived) || !it.Gone }

// canRerunSetup reports whether s may rerun the item's setup: only in a
// running session, where it runs in the setup window. With no session it
// would run hidden inside the picker for minutes.
func canRerunSetup(it *view.Item) bool { return it.Live && !it.Archived }

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func (m *Model) agentKey(k string) (tea.Model, tea.Cmd) {
	as := m.agents()
	switch k {
	case "j", "down", "ctrl+n":
		if m.agentSel < len(as)-1 {
			m.agentSel++
		}
	case "k", "up", "ctrl+p":
		if m.agentSel > 0 {
			m.agentSel--
		}
	case "enter":
		if a := m.SelectedAgent(); a != nil {
			return m, m.switchTo(m.Selected(), a.TmuxPane)
		}
	case "/":
		m.typingAgents = true
	case "esc":
		if m.agentFilter != "" {
			m.agentFilter, m.agentSel = "", 0
		} else {
			m.inAgents = false
		}
	case "left", "h", "tab", "shift+tab":
		m.inAgents, m.agentFilter = false, ""
	case "q":
		return m.leave()
	}
	return m, nil
}

// nextWaiting selects the item that has needed you longest, else the
// longest done: by Urgency, then the oldest Since.
func (m *Model) nextWaiting() {
	var best *view.Item
	for _, it := range m.visible() {
		if s := attention(it); s != status.NeedsYou && s != status.Done {
			continue
		}
		if best == nil || it.Urgency < best.Urgency ||
			(it.Urgency == best.Urgency && it.Since.Before(best.Since)) {
			best = it
		}
	}
	if best == nil {
		m.say("nothing is waiting on you")
		return
	}
	m.sel, m.want, m.inAgents, m.agentSel = best.ID, "", false, 0
}

// ago is a short age: now, 5m, 3h, 2d.
func ago(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

func trunc(s string, n int) string {
	if n <= 0 {
		return ""
	}
	return ansi.Truncate(s, n, "…")
}

func pad(s string, n int) string {
	s = trunc(s, n)
	return s + strings.Repeat(" ", max(0, n-lipgloss.Width(s)))
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
