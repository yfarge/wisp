package pick

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
)

// Actions are what the picker does to the world. The real ones drive tmux
// and run wisp; tests record the calls.
type Actions interface {
	// Start starts the item's session when it isn't running, resuming it
	// when archived, without going there.
	Start(it *Item) error
	// Switch goes to the item's running session, or to one of its panes.
	Switch(it *Item, tmuxPane string) error
	// Leave goes back to where you were; err says there's nowhere to go.
	Leave() error
	Remove(it *Item) error
	// Archive stops the session and hides the task; Enter resumes it.
	Archive(it *Item) error
	Rerun(it *Item) error
	// Create makes a task called name with from's repo, or adds the repo to it.
	Create(from *Item, name string) error
	// Unsaved counts uncommitted changes and unpushed commits; err says
	// git couldn't.
	Unsaved(it *Item) (dirty, unpushed int, err error)
}

// Refusal is an Unsaved error that says why removing would lose work git
// could count but no branch keeps, such as commits on a detached HEAD. It
// reads after the item's name: "has 2 commits on a detached HEAD".
type Refusal string

func (r Refusal) Error() string { return string(r) }

// SetupState is what the bottom line and detail need of a worktree's
// setup. Failed covers a run that died without finishing.
type SetupState struct{ Failed, Stale, Running bool }

// Options configure a picker.
type Options struct {
	// Serve keeps the picker running in the _wisp session: leaving switches
	// the client back instead of quitting.
	Serve      bool
	Actions    Actions
	Load       func() ([]*Item, error)
	SetupState func(*task.Worktree) SetupState
	// From is the session the picker was opened from (prefix + s records
	// it), selected when the picker opens; nil or "" selects the first row.
	From func() string
	// Restart reports that a newer wisp is installed, checked on each reload.
	Restart func() bool
	Now     func() time.Time
}

// Model is the picker.
type Model struct {
	opt   Options
	items []*Item

	sel     string // the selected row: an item key, or moreRow
	showAll bool   // show items with no session and archived ones

	filter, agentFilter  string
	typing, typingAgents bool
	inAgents             bool
	agentSel             int
	help                 bool
	confirm              *Item // remove, waiting for y
	confirmUnpushed      int
	creating             *Item // create, typing a name
	name                 string
	toast                string
	toastAt              time.Time
	w, h                 int
	restart              bool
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
	if opt.SetupState == nil {
		opt.SetupState = func(*task.Worktree) SetupState { return SetupState{} }
	}
	return &Model{opt: opt}
}

// Restart reports that the picker quit so a newer wisp can replace it.
func (m *Model) Restart() bool { return m.restart }

// SetItems replaces the items, keeping the selection on the same worktree.
func (m *Model) SetItems(items []*Item) {
	m.items = items
	m.fixSelection()
}

type reloadMsg struct{}
type doneMsg struct {
	text string
	err  error
	quit bool // a switch in a picker that isn't serving
}

// startedMsg is a session started by Enter, to switch to now unless you
// moved on meanwhile (moves changed).
type startedMsg struct {
	it    *Item
	pane  string
	moves int
	err   error
}

func reloadSoon() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return reloadMsg{} })
}

func (m *Model) Init() tea.Cmd {
	if m.opt.Load != nil {
		m.reload()
		return reloadSoon()
	}
	return nil
}

func (m *Model) reload() {
	if items, err := m.opt.Load(); err == nil {
		m.SetItems(items)
	} else {
		m.say("reload: " + err.Error())
	}
}

// reset puts a serving picker back to a fresh list, as prefix + s opens it.
func (m *Model) reset() {
	m.moves++
	m.sel, m.showAll = "", false
	if m.opt.From != nil {
		m.sel = m.opt.From() // kept if it's a row, else the first row
	}
	m.filter, m.agentFilter, m.typing, m.typingAgents = "", "", false, false
	m.inAgents, m.agentSel, m.help, m.confirm, m.creating, m.toast = false, 0, false, nil, nil, ""
	if m.opt.Load != nil {
		m.reload()
	}
	m.fixSelection()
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
	it     *Item
	depth  int // how many parents it is nested under
}

func (r row) id() string {
	if r.more > 0 {
		return moreRow
	}
	if r.it != nil {
		return r.it.Key
	}
	return ""
}

// visible is the items the list filter lets through.
func (m *Model) visible() []*Item {
	if m.filter == "" {
		return m.items
	}
	q := strings.ToLower(m.filter)
	var out []*Item
	for _, it := range m.items {
		hay := it.Key + " " + it.About
		for _, r := range it.Repos {
			hay += " " + r.Branch
		}
		for _, a := range it.Agents {
			hay += " " + a.Title
		}
		if strings.Contains(strings.ToLower(hay), q) {
			out = append(out, it)
		}
	}
	return out
}

var sectionNames = map[status.Status]string{
	status.NeedsYou: "NEEDS YOU", status.Done: "DONE", status.Working: "WORKING", status.Idle: "IDLE",
}

// nested is an item placed in its family.
type nested struct {
	it      *Item
	depth   int           // 0 for a row that stands alone
	section status.Status // its family's: the most urgent status among the family's members
}

// nest orders sorted items into families (Decision 12). Every item appears once.
// A sub task is nested under its parent when both are live (running, not
// archived) and both are in sorted; otherwise it stands alone. Families keep
// Sort's order, by their first member, and a sub task follows its parent in
// Sort's order. A family's section is its most urgent member's.
func nest(sorted []*Item) []nested {
	live := func(it *Item) bool { return it.Live && !it.Archived }
	byID := map[task.ID]*Item{}
	for _, it := range sorted {
		if it.SessionID != "" && live(it) {
			byID[it.SessionID] = it
		}
	}
	parentOf := func(it *Item) *Item {
		if it.ParentID == "" || !live(it) {
			return nil
		}
		if p := byID[it.ParentID]; p != it {
			return p
		}
		return nil
	}
	kids := map[*Item][]*Item{}
	var roots []*Item
	for _, it := range sorted {
		if p := parentOf(it); p != nil {
			kids[p] = append(kids[p], it)
		} else {
			roots = append(roots, it)
		}
	}
	index := map[*Item]int{}
	for i, it := range sorted {
		index[it] = i
	}
	seen := map[*Item]bool{}
	type block struct {
		first   int // the sorted position of its earliest member
		members []nested
	}
	var blocks []block
	// family lists root's family depth first, skipping anything already
	// placed, which is what ends a cyclic parent chain.
	family := func(root *Item) {
		b := block{first: len(sorted)}
		var statuses []status.Status
		var walk func(it *Item, depth int)
		walk = func(it *Item, depth int) {
			if seen[it] {
				return
			}
			seen[it] = true
			b.members = append(b.members, nested{it: it, depth: depth})
			b.first = min(b.first, index[it])
			statuses = append(statuses, it.Status())
			for _, k := range kids[it] {
				walk(k, depth+1)
			}
		}
		walk(root, 0)
		if len(b.members) == 0 {
			return
		}
		section := status.MostUrgent(statuses...)
		for i := range b.members {
			b.members[i].section = section
		}
		blocks = append(blocks, b)
	}
	for _, r := range roots {
		family(r)
	}
	// Items left over are in a cycle, with no root above them.
	for _, it := range sorted {
		family(it)
	}
	sort.SliceStable(blocks, func(i, j int) bool { return blocks[i].first < blocks[j].first })
	out := make([]nested, 0, len(sorted))
	for _, b := range blocks {
		out = append(out, b.members...)
	}
	return out
}

func (m *Model) rows() []row {
	placed := nest(m.visible())
	// A row's section is its family's; an item with no session or archived
	// stands alone, so those two come from the item.
	sectionOfRow := func(n nested) (section, title string, style lipgloss.Style, hide bool) {
		it := n.it
		if it.Archived {
			return "archived", "ARCHIVED", dim.Bold(true), true
		}
		if n.section == status.None {
			return "none", "NO SESSION", dim.Bold(true), true
		}
		return string(n.section), sectionNames[n.section], statusStyle(n.section).Bold(true), false
	}
	count := map[string]int{}
	hidden := 0
	for _, n := range placed {
		section, _, _, hide := sectionOfRow(n)
		count[section]++
		if hide {
			hidden++
		}
	}
	var rows []row
	last := "-"
	for _, n := range placed {
		section, title, style, hide := sectionOfRow(n)
		if hide && !m.showAll {
			continue
		}
		if section != last {
			last = section
			rows = append(rows, row{header: fmt.Sprintf("%s · %d", title, count[section]), style: style})
		}
		rows = append(rows, row{it: n.it, depth: n.depth})
	}
	if hidden > 0 && !m.showAll {
		rows = append(rows, row{more: hidden})
	}
	return rows
}

// selIndex finds the selected row by identity, so the cursor follows the
// worktree when rows reorder.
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
	if m.inAgents && len(m.Selected().agentsOrNil()) == 0 {
		m.inAgents = false
	}
}

func (it *Item) agentsOrNil() []*Agent {
	if it == nil {
		return nil
	}
	return it.Agents
}

// Selected is the selected item, nil on the collapsed line or when empty.
func (m *Model) Selected() *Item {
	rows := m.rows()
	if i := m.selIndex(rows); i >= 0 {
		return rows[i].it
	}
	return nil
}

// InAgents reports whether the focus is on the agents.
func (m *Model) InAgents() bool { return m.inAgents }

// agents is the selected item's agents, narrowed by the agent filter.
func (m *Model) agents() []*Agent {
	it := m.Selected()
	if it == nil {
		return nil
	}
	if m.agentFilter == "" {
		return it.Agents
	}
	q := strings.ToLower(m.agentFilter)
	var out []*Agent
	for _, a := range it.Agents {
		hay := strings.ToLower(strings.Join([]string{a.Title, a.Window, a.Reason, a.Recap, a.LastPrompt, a.LastReply}, " "))
		if strings.Contains(hay, q) {
			out = append(out, a)
		}
	}
	return out
}

// SelectedAgent is the chosen agent while the focus is on the agents.
func (m *Model) SelectedAgent() *Agent {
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
	case reloadMsg:
		// The restart replaces this process, which would cut off the wisp
		// commands an action is running, so it waits until there are none.
		if m.inFlight == 0 && m.opt.Restart != nil && m.opt.Restart() {
			m.restart = true
			return m, tea.Quit
		}
		m.reload()
		return m, reloadSoon()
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
		if m.opt.Load != nil {
			m.reload()
		}
	case startedMsg:
		m.inFlight--
		switch {
		case msg.err != nil:
			m.say(msg.err.Error())
		case msg.moves != m.moves:
			m.say("started " + msg.it.Key) // you've gone elsewhere since
		default:
			return m, m.switchCmd(msg.it, msg.pane)
		}
		if m.opt.Load != nil {
			m.reload()
		}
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
			return m, m.run("removing "+it.Key, func() error { return m.opt.Actions.Remove(it) }, "removed "+it.Key)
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
func (m *Model) switchTo(it *Item, pane string) tea.Cmd {
	if !it.canStart() {
		m.say(it.Key + "'s worktree is gone, so it can't start; x removes it")
		return nil
	}
	m.moves++
	if it.Live && !it.Archived {
		return m.switchCmd(it, pane)
	}
	m.say("starting " + it.Key + "…")
	moves := m.moves
	m.inFlight++
	return func() tea.Msg {
		return startedMsg{it: it, pane: pane, moves: moves, err: m.opt.Actions.Start(it)}
	}
}

func (m *Model) switchCmd(it *Item, pane string) tea.Cmd {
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
		m.sel = ""
		m.fixSelection()
	case "G", "end":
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
		if len(it.agentsOrNil()) > 0 {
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
		case !it.canRerunSetup():
			m.say("setup runs in " + it.Key + "'s session: enter starts it, and reruns setup that failed")
		default:
			return m, m.run("starting setup for "+it.Key, func() error { return m.opt.Actions.Rerun(it) }, "setup started for "+it.Key)
		}
	case "x":
		if it != nil {
			// Remove deletes the worktree but keeps the branch, so only
			// uncommitted changes would be lost.
			var why Refusal
			if dirty, unpushed, err := m.opt.Actions.Unsaved(it); errors.As(err, &why) {
				m.say(fmt.Sprintf("%s %s; not removing it", it.Key, why))
			} else if err != nil {
				m.say(fmt.Sprintf("couldn't check %s for unsaved work (%v); not removing it", it.Key, err))
			} else if dirty > 0 {
				m.say(fmt.Sprintf("%s has %d uncommitted %s; not removing it", it.Key, dirty, plural(dirty, "change", "changes")))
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
			return m, m.run("archiving "+it.Key, func() error { return m.opt.Actions.Archive(it) }, "archived "+it.Key+"; enter resumes it")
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
func (it *Item) canStart() bool { return (it.Live && !it.Archived) || !it.Gone() }

// canRerunSetup reports whether s may rerun the item's setup: only in a
// running session, where it runs in the setup window. With no session it
// would run hidden inside the picker for minutes.
func (it *Item) canRerunSetup() bool { return it.Live && !it.Archived }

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
// longest done.
func (m *Model) nextWaiting() {
	var best *Item
	for _, it := range m.visible() {
		s := it.Status()
		if s != status.NeedsYou && s != status.Done {
			continue
		}
		if best == nil || status.Rank(s) < status.Rank(best.Status()) ||
			(s == best.Status() && it.Since().Before(best.Since())) {
			best = it
		}
	}
	if best == nil {
		m.say("nothing is waiting on you")
		return
	}
	m.sel, m.inAgents, m.agentSel = best.Key, false, 0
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
