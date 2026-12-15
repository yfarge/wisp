package permissions

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"wisp/lib/gateway/claude"
)

// Permissions are a settings file's permission rules, as Claude Code
// writes them: Tool or Tool(specifier).
type Permissions struct{ Allow, Ask, Deny []string }

// Decide is what a repo's permission rules say about one tool call:
// "deny", "ask", "allow", or "" when they say nothing. input is the
// call's tool_input. Deny rules are checked first, then ask, then allow;
// the first that matches decides. Rules this doesn't know are ignored.
//
// The forms follow Claude Code (code.claude.com/docs/en/permissions):
//   - Bash: Bash or Bash(*) for every command; Bash(cmd) exactly; a *
//     anywhere matches any text (Bash(npm run *), Bash(git * main)), a
//     lone trailing " *" also the bare command; Bash(prefix:*) is the
//     older way to write Bash(prefix *). A compound command (&&, ||, ;,
//     |, |&, &, newlines) is allowed only when every part is, and denied
//     or asked when any part, even one in a subshell or substitution, is.
//   - Read(path) and Edit(path): gitignore patterns, //abs from the root,
//     ~/path from home, /path, ./path and path from the repo's folder (the
//     folder its rules were written for). Edit covers Write, MultiEdit
//     and NotebookEdit; Read covers Grep, Glob and LS, and a Read deny
//     stops Edit, Write and MultiEdit on the path too.
//   - a bare tool name takes every call of that tool; in deny and ask, a
//     tool-name glob (*, mcp__*) too.
//   - in deny and ask, Tool(param:value) takes a call whose top-level
//     field param is value (* for any text); one that leaves it out
//     never matches.
//   - Read and Edit deny and ask rules also reach the files a Bash
//     command names: its arguments, as paths, and its redirections.
//
// A deny or ask rule it can't fully check against the call (a form it
// doesn't know, a command it can't fully parse, a word it can't read as
// a path) makes it ask rather than allow. It isn't a full shell: what it
// models it models over-wide (a cd may not run, so words are checked
// from every folder the line could be in; a deny sees a program however
// it's quoted or pathed, and the commands inside sh -c and eval), and
// what it doesn't model (cd -, brace words, dynamic strings) makes it
// unsure. Deny and ask path rules fold case. Relative paths in the call
// resolve against repoDir.
func Decide(settings []byte, toolName string, input map[string]any, repoDir string) string {
	p, err := parsePermissions(settings)
	if err != nil {
		return ""
	}
	d, _ := p.decide(toolName, input, repoDir, repoDir)
	return d
}

func parsePermissions(settings []byte) (Permissions, error) {
	var s struct {
		Permissions Permissions `json:"permissions"`
	}
	if len(bytes.TrimSpace(settings)) == 0 {
		return s.Permissions, nil
	}
	err := json.Unmarshal(settings, &s)
	return s.Permissions, err
}

// decide is Decide for a call made from cwd. It also says which rule
// decided: "permissions.deny: Bash(rm *)". A deny or ask rule it can't
// fully check against the call (a form it doesn't know, a command it
// can't fully parse, a word it can't read as a path) means it never
// allows the call: it asks, naming the rule.
func (p Permissions) decide(tool string, ti map[string]any, cwd, repoDir string) (string, string) {
	unsure := ""
	for _, l := range []struct {
		kind  string
		rules []string
	}{{"deny", p.Deny}, {"ask", p.Ask}} {
		r, u := strictMatch(l.rules, l.kind == "deny", tool, ti, cwd, repoDir)
		if r != "" {
			return l.kind, "permissions." + l.kind + ": " + r
		}
		if u != "" && unsure == "" {
			unsure = "can't check permissions." + l.kind + ": " + u
		}
	}
	if unsure != "" {
		return "ask", unsure
	}
	if r := allowMatch(p.Allow, tool, ti, cwd, repoDir); r != "" {
		return "allow", "permissions.allow: " + r
	}
	return "", ""
}

// rule is one permission rule taken apart: Bash(npm run *) is Bash with
// the specifier "npm run *"; a bare Bash has none. A tool name with a *
// in it (mcp__*, *) is a glob over tool names.
type rule struct {
	text, tool, spec string
	bare, glob       bool
}

func parseRule(text string) (rule, bool) {
	t := strings.TrimSpace(text)
	open := strings.IndexByte(t, '(')
	if open < 0 {
		r := rule{text: t, tool: t, bare: true, glob: strings.Contains(t, "*")}
		return r, validToolName.MatchString(t)
	}
	if !strings.HasSuffix(t, ")") {
		return rule{}, false
	}
	r := rule{text: t, tool: t[:open], spec: strings.TrimSpace(t[open+1 : len(t)-1])}
	if !validToolName.MatchString(r.tool) {
		return rule{}, false
	}
	r.glob = strings.Contains(r.tool, "*")
	if r.spec == "*" && r.tool == "Bash" {
		r.bare, r.spec = true, ""
	}
	return r, true
}

var validToolName = regexp.MustCompile(`^[A-Za-z*][A-Za-z0-9_*]*$`)

// namesTool reports whether a rule's tool name, a glob or not, takes
// tool.
func namesTool(r rule, tool string) bool {
	if r.glob {
		return wildcard(r.tool, tool)
	}
	return covers(r.tool, tool)
}

// mayNameTool reports whether rule text it can't parse could be about
// tool: its name, as far as it reads, takes it.
func mayNameTool(text, tool string) bool {
	name, _, _ := strings.Cut(strings.TrimSpace(text), "(")
	name = strings.TrimSpace(name)
	if strings.Contains(name, "*") {
		return wildcard(name, tool)
	}
	return covers(name, tool) || (name == "Read" && slices.Contains(editTools, tool)) ||
		(tool == "Bash" && (name == "Read" || name == "Edit"))
}

var (
	editTools = []string{"Edit", "Write", "MultiEdit", "NotebookEdit"}
	readTools = []string{"Read", "NotebookRead", "Grep", "Glob", "LS"}
)

// covers reports whether a rule's tool name takes tool: its own name, and
// Edit and Read for their families.
func covers(ruleTool, tool string) bool {
	switch ruleTool {
	case tool:
		return true
	case "Edit":
		return slices.Contains(editTools, tool)
	case "Read":
		return slices.Contains(readTools, tool)
	}
	return false
}

// strictMatch is the deny or ask rule in list that takes the call, if
// any; else unsure is a rule it couldn't fully check against the call.
func strictMatch(list []string, deny bool, tool string, ti map[string]any, cwd, repoDir string) (match, unsure string) {
	if tool != "Bash" {
		return strictPath(list, deny, tool, ti, toolPath(tool, ti, cwd), repoDir, true)
	}
	command, _ := ti["command"].(string)
	sh := parseShell(command)
	pathRule := "" // the first Read or Edit path rule: Bash's files reach them
	for _, text := range list {
		r, ok := parseRule(text)
		if !ok {
			if mayNameTool(text, tool) && unsure == "" {
				unsure = text
			}
			continue
		}
		if (r.tool == "Read" || r.tool == "Edit") && !r.bare {
			if pathRule == "" {
				pathRule = r.text
			}
			continue
		}
		if !namesTool(r, tool) {
			continue
		}
		if r.bare {
			return r.text, ""
		}
		if r.glob {
			if unsure == "" {
				unsure = r.text
			}
			continue
		}
		if paramMatches(r.spec, ti) {
			return r.text, ""
		}
		for _, c := range sh.cmds {
			for _, words := range programForms(c.words) {
				if bashMatches(r.spec, strings.Join(words, " ")) {
					return r.text, ""
				}
			}
		}
		for _, c := range sh.cmds {
			if unsure == "" && doubtful(r.spec, c.words) {
				unsure = r.text
			}
		}
		if sh.uncertain && unsure == "" {
			unsure = r.text
		}
	}
	if pathRule == "" {
		return "", unsure
	}
	// The files the command names, read or written, against the Read
	// and Edit rules, as Claude Code checks cat, tee and redirections.
	for _, f := range fileUses(sh, cwd) {
		if f.unsure {
			if unsure == "" {
				unsure = pathRule
			}
			continue
		}
		as := "Read"
		if f.write {
			as = "Write"
		}
		if m, _ := strictPath(list, deny, as, nil, f.path, repoDir, false); m != "" {
			return m, ""
		}
	}
	if sh.uncertain && unsure == "" {
		unsure = pathRule
	}
	return "", unsure
}

// programForms are the ways a deny or ask rule may see a command: as
// written; past wrappers (sudo too) and assignments; with quotes and
// escapes taken out ("rm", \rm, r”m, $'r\x6d'); and with the program by
// its name in lower case (/bin/rm, RM: macOS's disks fold case).
func programForms(raw []string) [][]string {
	static := unwrap(staticWords(raw), true)
	forms := [][]string{raw, unwrap(raw, true), static}
	if len(static) > 0 {
		if name := strings.ToLower(filepath.Base(static[0])); name != static[0] {
			forms = append(forms, append([]string{name}, static[1:]...))
		}
	}
	return forms
}

// doubtful reports whether a command has a word it can't resolve (a
// brace, glob or dynamic word: {rm,x}, r?, $RM, $(…)) where a Bash rule
// could still take it: the rule's fixed words, before its first *,
// agree with the command's words before the doubtful one.
func doubtful(spec string, raw []string) bool {
	static := unwrap(staticWords(raw), true)
	off := len(raw) - len(static)
	k := -1
	for i := range static {
		if v := shellWord(raw[off+i]); v.dynamic || v.glob || v.brace {
			k = i
			break
		}
	}
	if k < 0 {
		return false
	}
	if s, ok := strings.CutSuffix(spec, ":*"); ok {
		spec = s + " *"
	}
	fixed, _, wild := strings.Cut(spec, "*")
	specWords := strings.Fields(fixed)
	if !wild && k > len(specWords) {
		return false // fixed words past the rule's end
	}
	partial := wild && !strings.HasSuffix(fixed, " ") // ls* takes lsof
	for i := 0; i < k && i < len(specWords); i++ {
		sw, cw := specWords[i], static[i]
		if i == 0 {
			sw, cw = strings.ToLower(sw), strings.ToLower(filepath.Base(cw))
		}
		if cw != sw && (!partial || i != len(specWords)-1 || !strings.HasPrefix(cw, sw)) {
			return false
		}
	}
	return true
}

// strictPath is strictMatch for a file tool working on path. Bare rules
// count only when bare is set: a Bash command's files are checked
// against path rules alone.
func strictPath(list []string, deny bool, tool string, ti map[string]any, path, repoDir string, bare bool) (match, unsure string) {
	// Path rules relative to the folder can be carved out of by a later
	// !pattern in the same list; anchored ones can't.
	var relRule string
	relViaDir := false
	for _, text := range list {
		r, ok := parseRule(text)
		if !ok {
			if bare && mayNameTool(text, tool) && unsure == "" {
				unsure = text
			}
			continue
		}
		applies := namesTool(r, tool) ||
			(deny && r.tool == "Read" && slices.Contains([]string{"Edit", "Write", "MultiEdit"}, tool))
		if !applies {
			continue
		}
		if r.bare {
			if bare {
				return r.text, ""
			}
			continue
		}
		if r.glob {
			if bare && unsure == "" {
				unsure = r.text
			}
			continue
		}
		if paramMatches(r.spec, ti) {
			return r.text, ""
		}
		if path == "" || !pathRuleTool(r) {
			continue
		}
		if neg, ok := strings.CutPrefix(r.spec, "!"); ok {
			if relRule != "" && !relViaDir {
				// Read relative to the folder, whatever follows the !.
				if m, via := pathMatchesAny(neg, path, repoDir, true, false); m && !via {
					relRule = ""
				}
			}
			continue
		}
		m, via := pathMatchesAny(r.spec, path, repoDir, true, true)
		if !m {
			continue
		}
		if anchored(r.spec) {
			return r.text, ""
		}
		relRule, relViaDir = r.text, via
	}
	return relRule, unsure
}

// paramMatches reports whether a Tool(param:value) rule takes the call:
// a top-level scalar input field set to value (* for any text). A field
// the call leaves out never matches; a tool's primary field (command,
// file_path, …) can't be matched this way.
func paramMatches(spec string, ti map[string]any) bool {
	m := paramRule.FindStringSubmatch(spec)
	if m == nil || primaryFields[m[1]] {
		return false
	}
	var v string
	switch x := ti[m[1]].(type) {
	case string:
		v = x
	case bool:
		v = strconv.FormatBool(x)
	case float64:
		v = strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		v = x.String()
	default:
		return false
	}
	return wildcard(strings.TrimSpace(m[2]), v)
}

var paramRule = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\s*:\s*(.*)$`)

var primaryFields = map[string]bool{"command": true, "file_path": true, "path": true, "notebook_path": true, "url": true}

// wildcard matches text against a pattern whose * stands for any text.
func wildcard(pattern, text string) bool {
	parts := strings.Split(pattern, "*")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	re, err := regexp.Compile(`(?s)^` + strings.Join(parts, ".*") + `$`)
	return err == nil && re.MatchString(text)
}

// fileUse is a file a Bash command names, absolute, and whether it
// writes it; unsure when a word can't be read as a path (it has $ or
// quotes the shell would change).
type fileUse struct {
	path          string
	write, unsure bool
}

// writers are the commands whose file arguments are written.
var writers = map[string]bool{"tee": true, "cp": true, "mv": true, "rm": true, "touch": true, "mkdir": true,
	"rmdir": true, "ln": true, "chmod": true, "chown": true, "truncate": true, "install": true}

// fileUses are the files a command line names: each command's words
// after the program (and --flag=value values), as the shell passes them,
// taken as paths from every folder the line could be in by then (a cd
// may not run, or not last), with globs expanded as the shell would; and
// its redirections' targets. A word that is a whole substitution is left
// to the commands inside it, which are checked themselves. After a cd it
// can't follow, a relative word is unsure.
func fileUses(sh shell, cwd string) []fileUse { return pathUses(sh, cwd, false) }

// namedPaths are the paths a command line names, to say which repos it
// works in: the files fileUses finds, each command's program when it's a
// path (./run.sh, ../backend/x), and where each cd or pushd could lead.
func namedPaths(command, cwd string) []string {
	var out []string
	for _, u := range pathUses(parseShell(command), cwd, true) {
		if u.path != "" {
			out = append(out, u.path)
		}
	}
	return out
}

func pathUses(sh shell, cwd string, routing bool) []fileUse {
	var out []fileUse
	dirs, lost := []string{cwd}, false
	add := func(raw string, write bool) {
		if strings.HasPrefix(raw, "$(") || strings.HasPrefix(raw, `"$(`) || strings.HasPrefix(raw, "`") || strings.HasPrefix(raw, "\"`") {
			return
		}
		v := shellWord(raw)
		if v.dynamic || v.brace {
			out = append(out, fileUse{unsure: true})
			return
		}
		u := v.text
		switch {
		case u == "":
			return
		case u == "~" || strings.HasPrefix(u, "~/"):
			home, err := os.UserHomeDir()
			if err != nil {
				out = append(out, fileUse{unsure: true})
				return
			}
			u = filepath.Join(home, strings.TrimPrefix(u, "~"))
		case strings.HasPrefix(u, "~"):
			out = append(out, fileUse{unsure: true})
			return
		}
		var paths []string
		switch {
		case filepath.IsAbs(u):
			paths = []string{u}
		case lost:
			out = append(out, fileUse{unsure: true})
			return
		default:
			for _, d := range dirs {
				paths = append(paths, filepath.Join(d, u))
			}
		}
		for _, p := range paths {
			if v.glob {
				if matches, _ := filepath.Glob(p); len(matches) > 0 {
					for _, m := range matches {
						out = append(out, fileUse{path: m, write: write})
					}
					continue
				}
			}
			out = append(out, fileUse{path: filepath.Clean(p), write: write})
		}
	}
	for _, c := range sh.cmds {
		words := unwrap(staticWords(c.words), true)
		off := len(c.words) - len(words)
		prog := ""
		if len(words) > 0 {
			prog = strings.ToLower(filepath.Base(words[0]))
		}
		switch prog {
		case "cd", "pushd", "popd":
			targets, ok := cdTargets(prog, c.words[off+1:], dirs)
			lost = lost || !ok
			dirs = addDirs(dirs, targets)
			if routing {
				for _, d := range targets {
					out = append(out, fileUse{path: d})
				}
			}
			continue
		}
		if routing && len(words) > 0 && strings.Contains(words[0], "/") {
			add(c.words[off], false)
		}
		write := writers[prog]
		if prog == "sed" {
			for _, w := range words[1:] {
				if strings.HasPrefix(w, "-i") || strings.HasPrefix(w, "--in-place") {
					write = true
				}
			}
		}
		for k := 1; k < len(words); k++ {
			raw := c.words[off+k]
			if strings.HasPrefix(words[k], "-") {
				_, v, ok := strings.Cut(raw, "=")
				if !ok {
					continue
				}
				raw = v
			}
			add(raw, write)
		}
		for _, r := range c.redirs {
			add(r.target, r.out)
		}
	}
	return out
}

// ansiC decodes the inside of a $'…' word as bash does; not ok for an
// escape it doesn't work out (\cX).
func ansiC(body string) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(body); i++ {
		c := body[i]
		if c != '\\' || i+1 >= len(body) {
			b.WriteByte(c)
			continue
		}
		i++
		switch e := body[i]; e {
		case 'a':
			b.WriteByte(7)
		case 'b':
			b.WriteByte(8)
		case 'e', 'E':
			b.WriteByte(27)
		case 'f':
			b.WriteByte(12)
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'v':
			b.WriteByte(11)
		case '\\', '\'', '"', '?':
			b.WriteByte(e)
		case 'x', 'u', 'U':
			most := map[byte]int{'x': 2, 'u': 4, 'U': 8}[e]
			j := i + 1
			for j < len(body) && j-i-1 < most && strings.IndexByte("0123456789abcdefABCDEF", body[j]) >= 0 {
				j++
			}
			if j == i+1 {
				b.WriteByte('\\')
				b.WriteByte(e)
				continue
			}
			n, _ := strconv.ParseUint(body[i+1:j], 16, 32)
			if e == 'x' {
				b.WriteByte(byte(n))
			} else {
				b.WriteRune(rune(n))
			}
			i = j - 1
		case '0', '1', '2', '3', '4', '5', '6', '7':
			j := i
			for j < len(body) && j-i < 3 && body[j] >= '0' && body[j] <= '7' {
				j++
			}
			n, _ := strconv.ParseUint(body[i:j], 8, 32)
			b.WriteByte(byte(n))
			i = j - 1
		case 'c':
			return "", false
		default:
			b.WriteByte('\\')
			b.WriteByte(e)
		}
	}
	return b.String(), true
}

// staticWords are words as the shell passes them where it can tell
// (quotes and escapes out), else as written.
func staticWords(words []string) []string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = shellWord(w).text
	}
	return out
}

// allowMatch is the allow rule that takes the call, if any; for a
// compound command, the first of those that take its parts.
func allowMatch(list []string, tool string, ti map[string]any, cwd, repoDir string) string {
	var rs []rule
	for _, text := range list {
		if r, ok := parseRule(text); ok && covers(r.tool, tool) {
			if r.bare {
				return r.text
			}
			rs = append(rs, r)
		}
	}
	if len(rs) == 0 {
		return ""
	}
	if tool == "Bash" {
		command, _ := ti["command"].(string)
		return allowBash(rs, command, cwd, repoDir)
	}
	path := toolPath(tool, ti, cwd)
	if path == "" {
		return ""
	}
	for _, r := range rs {
		if !pathRuleTool(r) || strings.HasPrefix(r.spec, "!") {
			continue
		}
		// Through a symlink, both the path asked for and where it leads
		// must match.
		if m, _ := pathMatchesAny(r.spec, path, repoDir, false, true); !m {
			continue
		}
		if m, _ := pathMatchesAny(r.spec, realPath(path), repoDir, false, true); m {
			return r.text
		}
	}
	return ""
}

// pathRuleTool reports whether a rule with a specifier is a path rule
// this matches: Read(…) and Edit(…), and X(*) for the other file tools,
// which takes the repo's folder.
func pathRuleTool(r rule) bool {
	return r.tool == "Read" || r.tool == "Edit" || (r.spec == "*" && slices.Contains(append(editTools, readTools...), r.tool))
}

// allowBash is the first Bash allow rule in rs used to approve a command, when
// every part of it is approved: by a rule, or as a cd that stays in the
// repo from every folder the line could be in. A command with parts no
// rule can vouch for (subshells, substitutions, here-docs, loops, a file
// it writes or reads by a redirect) isn't approved.
func allowBash(rs []rule, command, cwd, repoDir string) string {
	sh := parseShell(command)
	if sh.complex || len(sh.cmds) == 0 {
		return ""
	}
	first := ""
	home := realPath(cwd)
	dirs, moved, git := []string{home}, false, false
	for _, c := range sh.cmds {
		if len(c.redirs) > 0 {
			return ""
		}
		words := unwrap(c.words, false)
		prog := ""
		if len(words) > 0 {
			prog = shellWord(words[0]).text
		}
		if prog == "git" {
			git = true
		}
		used := ""
		for _, r := range rs {
			if strings.Contains(r.spec, "*") && runsOtherCommands(words) {
				continue // a wildcard can't approve what it would run
			}
			// What the wrappers run is what the rule must approve; an
			// exact rule may still name the wrapper.
			if bashMatches(r.spec, strings.Join(words, " ")) ||
				(!strings.Contains(r.spec, "*") && bashMatches(r.spec, strings.Join(c.words, " "))) {
				used = r.text
				break
			}
		}
		if prog == "cd" || prog == "pushd" || prog == "popd" {
			targets, ok := cdTargets(prog, words[1:], dirs)
			stays := ok
			for _, to := range targets {
				moved = moved || to != home
				stays = stays && within(to, realPath(repoDir))
			}
			if !ok {
				moved = true
			}
			dirs = addDirs(dirs, targets)
			if used == "" && stays {
				continue // a cd that stays in the repo needs no rule
			}
		}
		if used == "" {
			return ""
		}
		if first == "" {
			first = used
		}
	}
	if moved && git {
		return "" // git in a folder it cd'd into can run that folder's hooks
	}
	return first
}

// cdTargets are the folders a cd, pushd or popd with these arguments
// could lead to from any of dirs, symlinks resolved; not ok when it can't
// tell (cd -, popd, a target the shell would expand).
func cdTargets(prog string, args []string, dirs []string) ([]string, bool) {
	if prog == "popd" {
		return nil, false
	}
	for len(args) > 0 && (args[0] == "-L" || args[0] == "-P" || args[0] == "-e" || args[0] == "-@" || args[0] == "--") {
		args = args[1:]
	}
	var to string
	switch {
	case len(args) == 0 && prog == "cd":
		to = "~"
	case len(args) != 1:
		return nil, false
	default:
		v := shellWord(args[0])
		if v.dynamic || v.glob || v.brace || v.text == "" || v.text == "-" ||
			(prog == "pushd" && (strings.HasPrefix(v.text, "+") || strings.HasPrefix(v.text, "-"))) {
			return nil, false
		}
		to = v.text
	}
	if to == "~" || strings.HasPrefix(to, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, false
		}
		to = filepath.Join(home, strings.TrimPrefix(to, "~"))
	} else if strings.HasPrefix(to, "~") {
		return nil, false
	}
	if filepath.IsAbs(to) {
		return []string{realPath(to)}, true
	}
	var out []string
	for _, d := range dirs {
		out = append(out, realPath(filepath.Join(d, to)))
	}
	return out, true
}

// addDirs adds folders to a set of them.
func addDirs(dirs, more []string) []string {
	for _, d := range more {
		if !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	return dirs
}

// word is what the shell makes of one word when it can tell: quotes and
// escapes taken out. dynamic: it has $ or ` the shell would expand (text
// is then the word as written); glob: an unquoted * ? or [; brace: an
// unquoted {…,…} or {a..b}.
type word struct {
	text                 string
	dynamic, glob, brace bool
}

func shellWord(w string) word {
	var b strings.Builder
	var out word
	dynamic := word{text: w, dynamic: true}
	for i := 0; i < len(w); {
		c := w[i]
		switch {
		case (c == '<' || c == '>') && i+1 < len(w) && w[i+1] == '(':
			return dynamic // <(…), >(…): a file made on the fly
		case c == '\\':
			if i+1 < len(w) {
				b.WriteByte(w[i+1])
			}
			i += 2
		case c == '\'':
			j := strings.IndexByte(w[i+1:], '\'')
			if j < 0 {
				return dynamic
			}
			b.WriteString(w[i+1 : i+1+j])
			i += j + 2
		case c == '$' && i+1 < len(w) && w[i+1] == '\'':
			j := i + 2
			for j < len(w) && w[j] != '\'' {
				if w[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(w) {
				return dynamic
			}
			text, ok := ansiC(w[i+2 : j])
			if !ok {
				return dynamic
			}
			b.WriteString(text)
			i = j + 1
		case c == '"':
			i++
			for i < len(w) && w[i] != '"' {
				if w[i] == '\\' && i+1 < len(w) && strings.IndexByte("$`\"\\\n", w[i+1]) >= 0 {
					b.WriteByte(w[i+1])
					i += 2
					continue
				}
				if w[i] == '$' || w[i] == '`' {
					return dynamic
				}
				b.WriteByte(w[i])
				i++
			}
			if i >= len(w) {
				return dynamic
			}
			i++
		case c == '$' || c == '`':
			return dynamic
		case c == '*' || c == '?' || c == '[':
			out.glob = true
			b.WriteByte(c)
			i++
		case c == '{':
			rest := w[i+1:]
			if end := strings.IndexByte(rest, '}'); end > 0 && (strings.Contains(rest[:end], ",") || strings.Contains(rest[:end], "..")) {
				out.brace = true
			}
			b.WriteByte(c)
			i++
		default:
			b.WriteByte(c)
			i++
		}
	}
	out.text = b.String()
	return out
}

// bashMatches reports whether a Bash rule's specifier takes one command:
// exactly, or with each * standing for any text.
func bashMatches(spec, command string) bool {
	if s, ok := strings.CutSuffix(spec, ":*"); ok {
		spec = s + " *"
	}
	command = strings.TrimSpace(command)
	if !strings.Contains(spec, "*") {
		return spec == command
	}
	if base, ok := strings.CutSuffix(spec, " *"); ok && !strings.Contains(base, "*") && command == base {
		return true
	}
	parts := strings.Split(spec, "*")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	re, err := regexp.Compile(`(?s)^` + strings.Join(parts, ".*") + `$`)
	return err == nil && re.MatchString(command)
}

// unwrap strips what Claude Code strips before matching a Bash rule: the
// wrappers timeout, time, nice, nohup, stdbuf, command, builtin, noglob
// and a bare xargs; with assignments (for a deny or ask, which match past
// any), leading VAR=value too, and exec and env with what they set.
func unwrap(words []string, assignments bool) []string {
	for len(words) > 0 {
		w := words[0]
		if assignments && assignment.MatchString(w) {
			words = words[1:]
			continue
		}
		rest := words[1:]
		name := w
		if assignments {
			name = strings.ToLower(filepath.Base(w)) // a deny sees /usr/bin/env, ENV
		}
		switch name {
		case "sudo", "doas":
			if !assignments {
				return words
			}
			var ok bool
			if rest, ok = skipSudo(rest, name); !ok {
				return words
			}
		case "busybox":
			if !assignments || len(rest) == 0 || strings.HasPrefix(rest[0], "-") {
				return words
			}
		case "nohup", "builtin", "noglob":
		case "time":
			rest = skipFlags(rest, nil)
		case "command":
			if len(rest) > 0 && (rest[0] == "-v" || rest[0] == "-V") {
				return words
			}
			rest = skipFlags(rest, nil)
		case "nice":
			rest = skipFlags(rest, []string{"-n"})
		case "stdbuf":
			rest = skipFlags(rest, []string{"-i", "-o", "-e"})
		case "timeout":
			rest = skipFlags(rest, []string{"-s", "-k"})
			if len(rest) == 0 {
				return words
			}
			rest = rest[1:] // the duration
		case "xargs":
			if len(rest) == 0 || strings.HasPrefix(rest[0], "-") {
				return words
			}
		case "exec":
			if !assignments {
				return words
			}
			rest = skipFlags(rest, []string{"-a"})
		case "env":
			if !assignments {
				return words
			}
		envArgs:
			for len(rest) > 0 {
				switch f := rest[0]; {
				case f == "-i" || f == "-" || f == "-0" || f == "-v" || f == "--" ||
					f == "--ignore-environment" || f == "--null" || f == "--debug" || strings.HasPrefix(f, "--unset="):
					rest = rest[1:]
				case f == "-u" && len(rest) > 1:
					rest = rest[2:]
				case strings.HasPrefix(f, "-"):
					return words // -S, -C and the like: not followed
				case assignment.MatchString(f):
					rest = rest[1:]
				default:
					break envArgs
				}
			}
		default:
			return words
		}
		words = rest
	}
	return words
}

// skipSudo drops sudo's or doas's options and assignments; not ok for an
// option it doesn't know.
func skipSudo(words []string, name string) ([]string, bool) {
	withValue, flags := "ugCDhpRrTtU", "AbEHnPSiks"
	if name == "doas" {
		withValue, flags = "uC", "LnSs"
	}
	for len(words) > 0 {
		f := words[0]
		switch {
		case f == "--":
			return words[1:], true
		case assignment.MatchString(f):
			words = words[1:]
		case strings.HasPrefix(f, "--"):
			long := map[string]bool{"--preserve-env": true, "--login": true, "--shell": true, "--non-interactive": true,
				"--stdin": true, "--set-home": true, "--background": true}
			_, _, hasValue := strings.Cut(f, "=")
			if !hasValue && !long[f] {
				return nil, false
			}
			words = words[1:]
		case len(f) > 1 && f[0] == '-':
			if strings.IndexByte(withValue, f[1]) >= 0 {
				if len(f) == 2 {
					if len(words) < 2 {
						return nil, false
					}
					words = words[1:]
				}
				words = words[1:]
				continue
			}
			for _, r := range f[1:] {
				if !strings.ContainsRune(flags, r) {
					return nil, false
				}
			}
			words = words[1:]
		default:
			return words, true
		}
	}
	return nil, false
}

var assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// skipFlags drops leading flags; those in withValue take the next word.
func skipFlags(words []string, withValue []string) []string {
	for len(words) > 0 && strings.HasPrefix(words[0], "-") && words[0] != "-" {
		if words[0] == "--" {
			return words[1:]
		}
		if slices.Contains(withValue, words[0]) && len(words) > 1 {
			words = words[1:]
		}
		words = words[1:]
	}
	return words
}

// runsOtherCommands reports whether a command runs, deletes or writes
// through its arguments in a way a prefix rule can't approve: an exec
// wrapper, or find with an action.
func runsOtherCommands(words []string) bool {
	if len(words) == 0 {
		return false
	}
	switch filepath.Base(shellWord(words[0]).text) {
	case "watch", "setsid", "ionice", "flock", "env", "xargs", "exec", "eval", "source", ".", "sudo", "doas", "busybox":
		return true
	case "bash", "sh", "zsh", "dash", "ksh", "fish", "csh", "tcsh", "ash", "mksh", "yash":
		for _, w := range words[1:] {
			if strings.HasPrefix(w, "--command") || strings.HasPrefix(w, "--init-command") ||
				(strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "--") && strings.ContainsAny(w, "cC")) {
				return true
			}
		}
	case "find":
		for _, w := range words[1:] {
			switch w {
			case "-exec", "-execdir", "-ok", "-okdir", "-delete", "-rm", "-fprint", "-fprint0", "-fprintf", "-fls", "-files0-from":
				return true
			}
		}
	}
	return false
}

// toolPath is the file or folder a file tool works on, made absolute
// against cwd: "" for a call without one.
func toolPath(tool string, ti map[string]any, cwd string) string {
	key := claude.PathKey(tool)
	if key == "" {
		return ""
	}
	p, _ := ti[key].(string)
	if p == "" && (tool == "Grep" || tool == "Glob" || tool == "LS") {
		p = cwd
	}
	if p == "" {
		return ""
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(cwd, p)
	}
	return filepath.Clean(p)
}

// anchored reports whether a path pattern is anchored at a fixed folder
// (//, ~/, /, ./) rather than relative to the repo's folder.
func anchored(spec string) bool {
	return strings.HasPrefix(spec, "/") || strings.HasPrefix(spec, "~/") || strings.HasPrefix(spec, "./")
}

// pathMatchesAny reports whether a Read or Edit pattern takes path (and
// whether it did through a folder above it), with deny-side depth rules
// when strict. For a deny, the path and where it leads both count.
func pathMatchesAny(spec, path, repoDir string, strict, followLinks bool) (bool, bool) {
	paths := []string{path}
	if followLinks && strict {
		if r := realPath(path); r != path {
			paths = append(paths, r)
		}
	}
	for _, p := range paths {
		if m, via := pathMatches(spec, p, repoDir, strict); m {
			return m, via
		}
	}
	return false, false
}

// pathMatches applies one gitignore-style pattern to an absolute path.
func pathMatches(spec, path, repoDir string, strict bool) (match, viaDir bool) {
	base, pat, floating := repoDir, spec, false
	switch {
	case strings.HasPrefix(spec, "//"):
		base, pat = "/", spec[2:]
	case strings.HasPrefix(spec, "~/"):
		home, err := os.UserHomeDir()
		if err != nil {
			return false, false
		}
		base, pat = home, spec[2:]
	case strings.HasPrefix(spec, "/"), strings.HasPrefix(spec, "./"):
		pat = strings.TrimPrefix(strings.TrimPrefix(spec, "."), "/")
	default:
		// A pattern without a folder in it matches at any depth; so,
		// in a deny or ask, does one folder followed by /**.
		trimmed := strings.TrimSuffix(pat, "/")
		floating = !strings.Contains(trimmed, "/") || (strict && oneFolderThenAll.MatchString(pat))
	}
	pat = strings.TrimSuffix(pat, "/")
	if pat == "" {
		return false, false
	}
	if floating && !strings.HasPrefix(pat, "**/") {
		pat = "**/" + pat
	}
	// The pattern's fixed folders, so a pattern written through a
	// symlinked folder matches at the folder's real place too.
	segs := strings.Split(pat, "/")
	fixed := 0
	for fixed < len(segs)-1 && !strings.ContainsAny(segs[fixed], "*?[\\") {
		fixed++
	}
	dir := filepath.Join(append([]string{base}, segs[:fixed]...)...)
	re, err := globRegexp(strings.Join(segs[fixed:], "/"), strict)
	if err != nil {
		return false, false
	}
	if strict {
		// A deny or ask folds case: macOS's disks usually do.
		path = strings.ToLower(path)
	}
	for _, d := range uniq(dir, realPath(dir)) {
		if strict {
			d = strings.ToLower(d)
		}
		rel, err := filepath.Rel(d, path)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
			continue
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		// gitignore: a pattern that takes a folder takes what's in it.
		for i := 1; i <= len(parts); i++ {
			if re.MatchString(strings.Join(parts[:i], "/")) {
				return true, i < len(parts)
			}
		}
	}
	return false, false
}

var oneFolderThenAll = regexp.MustCompile(`^[^/*?\[]+/\*\*$`)

func uniq(a, b string) []string {
	if a == b {
		return []string{a}
	}
	return []string{a, b}
}

// globRegexp turns a gitignore glob into an expression over a slash path:
// * and ? stay within a folder, ** crosses folders, [..] is a class;
// with foldCase, case is ignored.
func globRegexp(glob string, foldCase bool) (*regexp.Regexp, error) {
	var b strings.Builder
	if foldCase {
		b.WriteString("(?i)")
	}
	b.WriteString("^")
	segs := strings.Split(glob, "/")
	for i, s := range segs {
		last := i == len(segs)-1
		if s == "**" {
			if last {
				b.WriteString(".*")
			} else {
				b.WriteString("(?:[^/]*/)*")
			}
			continue
		}
		for j := 0; j < len(s); j++ {
			switch c := s[j]; c {
			case '*':
				b.WriteString("[^/]*")
			case '?':
				b.WriteString("[^/]")
			case '\\':
				if j+1 < len(s) {
					j++
					b.WriteString(regexp.QuoteMeta(s[j : j+1]))
				}
			case '[':
				end := strings.IndexByte(s[j+1:], ']')
				if end < 0 {
					b.WriteString(`\[`)
					continue
				}
				class := s[j+1 : j+1+end]
				if strings.HasPrefix(class, "!") {
					class = "^" + class[1:]
				}
				b.WriteString("[" + strings.ReplaceAll(class, `\`, `\\`) + "]")
				j += end + 1
			default:
				b.WriteString(regexp.QuoteMeta(string(c)))
			}
		}
		if !last {
			b.WriteString("/")
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// shellCmd is one simple command of a shell command line: its words as
// written (quotes kept), and the files its redirections name.
type shellCmd struct {
	words, herestrings []string
	redirs             []redir
}

// redir is a file a command's redirection names, and whether it writes
// it (>, >>, &>) or reads it (<).
type redir struct {
	target string
	out    bool
}

// shell is a command line taken apart. complex marks parts no rule can
// vouch for: subshells, substitutions, here-docs, control flow, an
// unclosed quote, an operator with nothing after it. uncertain marks a
// line whose commands it may not all have found: an unclosed quote or
// substitution, unbalanced parentheses.
type shell struct {
	cmds               []shellCmd
	complex, uncertain bool
	// stdinShell marks a shell that reads its commands from its input:
	// what a pipe gives it isn't seen.
	stdinShell bool
}

// parseShell splits a command line into its simple commands, at &&, ||,
// ;, |, |&, &, newlines and parentheses, outside quotes. The commands
// inside $(…) and `…` are listed too, so a deny can see them. It doesn't
// expand anything.
func parseShell(command string) shell {
	var sh shell
	var cur shellCmd
	var word strings.Builder
	inWord, redirect := false, ""
	lastOp := ""
	var heredocs []heredoc // here-docs whose bodies come next
	cmdHeredocs := 0       // where the current command's here-docs start
	piped := false         // with a shell reading its input, what it's fed isn't seen

	endWord := func() {
		if !inWord {
			return
		}
		w := word.String()
		word.Reset()
		inWord = false
		if redirect == "<<" {
			// A here-doc: its body comes from the next line.
			dash := strings.HasPrefix(w, "-")
			heredocs = append(heredocs, hereDelimiter(strings.TrimPrefix(w, "-"), dash))
			redirect = ""
			return
		}
		if redirect == "<<<" {
			cur.herestrings = append(cur.herestrings, w)
			redirect = ""
			return
		}
		if redirect != "" {
			dup := strings.HasSuffix(redirect, "&") && (w == "-" || allDigits(w))
			if !dup && w != "/dev/null" {
				cur.redirs = append(cur.redirs, redir{w, strings.Contains(redirect, ">")})
			}
			redirect = ""
			return
		}
		cur.words = append(cur.words, w)
	}
	endCmd := func(op string) {
		endWord()
		if redirect != "" {
			sh.complex = true
			redirect = ""
		}
		if len(cur.words) == 0 && len(cur.redirs) == 0 && len(cur.herestrings) == 0 {
			if binaryOp(op) || (op == "" && binaryOp(lastOp)) {
				sh.complex = true // `&& x`, `x &&`
			}
		} else {
			// What a shell reads on its input runs as commands: a shell's,
			// or one it starts (bash -c sh, eval sh).
			outer := sh.stdinShell
			sh.stdinShell = false
			toShell, unsure := feedsShell(sh.addCmd(cur))
			toShell = toShell || sh.stdinShell
			sh.stdinShell = outer
			for k := cmdHeredocs; k < len(heredocs); k++ {
				heredocs[k].toShell = toShell
			}
			if toShell {
				sh.complex, sh.stdinShell = true, true
				sh.uncertain = sh.uncertain || unsure
				for _, r := range cur.redirs {
					if !r.out && shellWord(r.target).dynamic {
						sh.uncertain = true // sh < <(…): input made here
					}
				}
				for _, w := range cur.herestrings {
					sh.nest(shellWord(w))
				}
			}
		}
		cmdHeredocs = len(heredocs)
		if op == "|" || op == "|&" {
			piped = true
		}
		cur = shellCmd{}
		if op != "" {
			lastOp = op
		}
	}
	nested := func(inner string, closed bool) {
		sh.complex = true
		in := parseShell(inner)
		sh.cmds = append(sh.cmds, in.cmds...)
		sh.uncertain = sh.uncertain || in.uncertain || !closed
		sh.stdinShell = sh.stdinShell || in.stdinShell
	}
	depth := 0 // of ( and )

	s := command
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\\':
			if i+1 < len(s) && s[i+1] == '\n' {
				i += 2
				continue
			}
			end := min(i+2, len(s))
			word.WriteString(s[i:end])
			inWord = true
			i = end
		case c == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			end := len(s)
			if j < 0 {
				sh.complex, sh.uncertain = true, true
			} else {
				end = i + 1 + j + 1
			}
			word.WriteString(s[i:end])
			inWord = true
			i = end
		case c == '"':
			j := i + 1
			for j < len(s) && s[j] != '"' {
				switch {
				case s[j] == '\\':
					j += 2
					continue
				case s[j] == '`':
					end, closed := backquoteEnd(s, j)
					nested(inside(s, j+1, end, closed), closed)
					j = end
					continue
				case s[j] == '$' && j+1 < len(s) && s[j+1] == '(':
					end, closed := substitutionEnd(s, j)
					nested(inside(s, j+2, end, closed), closed)
					j = end
					continue
				}
				j++
			}
			if j >= len(s) {
				sh.complex, sh.uncertain = true, true
				j = len(s) - 1
			}
			word.WriteString(s[i : j+1])
			inWord = true
			i = j + 1
		case c == '$' && i+1 < len(s) && s[i+1] == '(':
			end, closed := substitutionEnd(s, i)
			nested(inside(s, i+2, end, closed), closed)
			word.WriteString(s[i:end])
			inWord = true
			i = end
		case c == '`':
			end, closed := backquoteEnd(s, i)
			nested(inside(s, i+1, end, closed), closed)
			word.WriteString(s[i:end])
			inWord = true
			i = end
		case c == '#' && !inWord:
			j := strings.IndexByte(s[i:], '\n')
			if j < 0 {
				j = len(s) - i
			}
			i += j
		case c == ' ' || c == '\t':
			endWord()
			i++
		case c == '\n' || c == ';':
			endCmd(string(c))
			i++
			if c == '\n' {
				for _, h := range heredocs {
					body, end, found := hereBody(s, i, h)
					i = end
					if !found {
						sh.uncertain = true // it swallows the rest
					}
					if h.toShell {
						if h.quoted || !strings.ContainsAny(body, "$`\\") {
							sh.nestText(body)
						} else {
							sh.uncertain = true // its commands depend on what it expands
						}
					}
					if !h.quoted {
						// An unquoted body runs its substitutions.
						for k := 0; k < len(body); k++ {
							switch {
							case body[k] == '\\':
								k++
							case body[k] == '$' && k+1 < len(body) && body[k+1] == '(':
								e, ok := substitutionEnd(body, k)
								nested(inside(body, k+2, e, ok), ok)
								k = e - 1
							case body[k] == '`':
								e, ok := backquoteEnd(body, k)
								nested(inside(body, k+1, e, ok), ok)
								k = e - 1
							}
						}
					}
				}
				heredocs, cmdHeredocs = nil, 0
			}
		case c == '&' && i+1 < len(s) && s[i+1] == '&':
			endCmd("&&")
			i += 2
		case c == '|' && i+1 < len(s) && (s[i+1] == '|' || s[i+1] == '&'):
			endCmd(s[i : i+2])
			i += 2
		case c == '|':
			endCmd("|")
			i++
		case c == '&' && i+1 < len(s) && s[i+1] == '>':
			endWord()
			op := "&>"
			if strings.HasPrefix(s[i:], "&>>") {
				op = "&>>"
			}
			redirect = op
			i += len(op)
		case c == '&':
			endCmd("&")
			i++
		case c == '(' || c == ')':
			endCmd(string(c))
			sh.complex = true
			if c == '(' {
				depth++
			} else if depth--; depth < 0 {
				sh.uncertain = true
			}
			i++
		case (c == '<' || c == '>') && i+1 < len(s) && s[i+1] == '(' && !inWord:
			// Process substitution: its commands run, and it names a
			// file that's made here. A shell in >(…) reads what the
			// command writes, as through a pipe: unseen.
			end, closed := substitutionEnd(s, i)
			outer := sh.stdinShell
			sh.stdinShell = false
			nested(inside(s, i+2, end, closed), closed)
			if c == '>' && sh.stdinShell {
				sh.uncertain = true
			}
			sh.stdinShell = sh.stdinShell || outer
			word.WriteString(s[i:end])
			inWord = true
			i = end
		case c == '>' || c == '<':
			if inWord && allDigits(word.String()) {
				word.Reset() // 2> names a descriptor, not a word
				inWord = false
			}
			endWord()
			// The operator ends before a < or > that opens a process
			// substitution: >|>(sh) is >| then >(sh).
			j := i + 1
			for j < len(s) && strings.IndexByte("<>&|", s[j]) >= 0 && j-i < 3 &&
				(s[j] != '<' && s[j] != '>' || j+1 >= len(s) || s[j+1] != '(') {
				j++
			}
			op := s[i:j]
			if strings.HasPrefix(op, "<<") && op != "<<<" {
				sh.complex = true // a here-doc
			}
			redirect = op
			i = j
		default:
			word.WriteByte(c)
			inWord = true
			i++
		}
	}
	endCmd("")
	if depth != 0 || (sh.stdinShell && piped) {
		sh.uncertain = true
	}
	return sh
}

// heredoc is a here-doc's delimiter as the shell reads it (quotes out),
// whether its body is text (a quoted delimiter) and whether leading tabs
// are dropped (<<-).
type heredoc struct {
	delim                 string
	quoted, dash, toShell bool
}

func hereDelimiter(w string, dash bool) heredoc {
	return heredoc{
		delim:  strings.NewReplacer(`'`, "", `"`, "", `\`, "").Replace(w),
		quoted: strings.ContainsAny(w, `'"\`),
		dash:   dash,
	}
}

// hereBody is the body of a here-doc that starts at i, where the text
// after it starts, and whether its delimiter line was found.
func hereBody(s string, i int, h heredoc) (body string, end int, found bool) {
	start := i
	for i < len(s) {
		line, _, _ := strings.Cut(s[i:], "\n")
		lineStart := i
		i = min(i+len(line)+1, len(s))
		l := line
		if h.dash {
			l = strings.TrimLeft(l, "\t")
		}
		if l == h.delim {
			return s[start:lineStart], i, true
		}
	}
	return s[start:], len(s), false
}

// addCmd adds a simple command, taking off the shell's keywords: a loop
// or a condition can't be vouched for, but the commands in it are still
// seen.
func (sh *shell) addCmd(c shellCmd) []string {
keywords:
	for len(c.words) > 0 {
		switch c.words[0] {
		case "if", "then", "else", "elif", "while", "until", "do", "!", "{":
			sh.complex = true
			c.words = c.words[1:]
		case "fi", "done", "esac", "}", "for", "case", "select", "function":
			sh.complex = true
			return nil
		default:
			break keywords
		}
	}
	if len(c.words) > 0 || len(c.redirs) > 0 {
		sh.cmds = append(sh.cmds, c)
		sh.innerCommands(c)
	}
	return c.words
}

// innerCommands adds the command lines a command runs from its arguments
// (sh -c '…', eval …), and marks the line uncertain where it can't see
// into what runs (a dynamic string, source of a dynamic file, env -S).
func (sh *shell) innerCommands(c shellCmd) {
	static := staticWords(c.words)
	words := unwrap(static, true)
	off := len(static) - len(words)
	if len(words) == 0 {
		return
	}
	arg := func(k int) word { return shellWord(c.words[off+k]) }
	switch strings.ToLower(filepath.Base(words[0])) {
	case "bash", "sh", "zsh", "dash", "ksh", "fish", "csh", "tcsh", "ash", "mksh", "yash":
		opts := shellOptions(words, arg)
		if opts.unsure {
			sh.complex, sh.uncertain = true, true
			return
		}
		for _, k := range opts.run {
			sh.complex = true
			if k >= len(words) {
				sh.uncertain = true // -c with no string
				continue
			}
			sh.nest(arg(k))
		}
		for _, text := range opts.inline {
			sh.complex = true
			sh.nestText(text)
		}
	case "sudo", "doas":
		// unwrap leaves these only before what it can't follow.
		if len(words) > 1 {
			sh.complex, sh.uncertain = true, true
		}
	case "eval":
		sh.complex = true
		var parts []string
		for k := 1; k < len(words); k++ {
			v := arg(k)
			if v.dynamic {
				sh.uncertain = true
				return
			}
			parts = append(parts, v.text)
		}
		sh.nest(word{text: strings.Join(parts, " ")})
	case "source", ".":
		sh.complex = true
		if len(words) < 2 || arg(1).dynamic {
			sh.uncertain = true
		}
	case "env":
		// unwrap leaves env only before what it can't follow: -S, -C.
		if len(words) > 1 {
			sh.complex, sh.uncertain = true, true
		}
	}
}

// shellOpts is what a shell's arguments say about where its commands
// come from: run, the indexes of the strings it runs (its -c string, past
// every option as bash reads them; fish's -c and -C values), an index of
// len(words) for one that's missing; inline, strings given in the same
// word (fish --command=…); stdin, whether it reads commands from its
// input (no script named, or -s); unsure, an option it can't read.
type shellOpts struct {
	run           []int
	inline        []string
	stdin, unsure bool
}

var shells = map[string]bool{"bash": true, "sh": true, "zsh": true, "dash": true, "ksh": true, "fish": true,
	"csh": true, "tcsh": true, "ash": true, "mksh": true, "yash": true}

func shellOptions(words []string, arg func(int) word) shellOpts {
	if strings.ToLower(filepath.Base(words[0])) == "fish" {
		return fishOptions(words, arg)
	}
	var o shellOpts
	seenC, k := false, 1
options:
	for ; k < len(words); k++ {
		w := words[k]
		switch {
		case arg(k).dynamic:
			o.unsure = true
			return o
		case w == "--" || w == "-":
			k++
			break options
		case w == "-o" || w == "+o" || w == "-O" || w == "+O" || w == "--rcfile" || w == "--init-file":
			k++
		case strings.HasPrefix(w, "--"):
		case strings.HasPrefix(w, "-") || strings.HasPrefix(w, "+"):
			if strings.Contains(w[1:], "c") {
				seenC = true
			}
			if strings.Contains(w[1:], "s") {
				o.stdin = true
			}
		default:
			break options
		}
	}
	switch {
	case seenC:
		o.run, o.stdin = []int{k}, false
	case k >= len(words):
		o.stdin = true // no script: commands come on stdin
	}
	return o
}

// fishLongOptions are fish's long options; it takes any unique prefix.
var fishLongOptions = []string{"command", "init-command", "debug", "debug-output", "debug-stack-frames",
	"features", "profile", "profile-startup", "interactive", "login", "no-config", "no-execute",
	"print-rusage-self", "print-debug-categories", "private", "help", "version"}

// fishLongOption is the long option a word names, by its whole name or a
// unique prefix; not ok for one it doesn't know or can't tell.
func fishLongOption(given string) (string, bool) {
	found := ""
	for _, name := range fishLongOptions {
		if name == given {
			return name, true
		}
		if strings.HasPrefix(name, given) {
			if found != "" {
				return "", false
			}
			found = name
		}
	}
	return found, found != ""
}

// fishOptions reads fish's arguments as its getopt does: options may come
// after the script, and -c, -C (--command, --init-command) each take a
// value, all of which run.
func fishOptions(words []string, arg func(int) word) shellOpts {
	var o shellOpts
	command, script := false, false
	value := func(k int, rest string, runs bool) int {
		switch {
		case rest != "" && runs:
			o.inline = append(o.inline, rest)
		case rest == "":
			k++
			if runs {
				o.run = append(o.run, k)
			}
		}
		return k
	}
	for k := 1; k < len(words); k++ {
		w := words[k]
		if arg(k).dynamic {
			o.unsure = true
			return o
		}
		switch {
		case w == "--":
			script = script || k+1 < len(words)
			k = len(words)
		case strings.HasPrefix(w, "--"):
			given, v, has := strings.Cut(w[2:], "=")
			name, ok := fishLongOption(given)
			if !ok {
				o.unsure = true
				return o
			}
			runs := name == "command" || name == "init-command"
			command = command || name == "command"
			switch name {
			case "command", "init-command", "debug", "debug-output", "features", "profile", "profile-startup", "debug-stack-frames":
				if has {
					if runs {
						o.inline = append(o.inline, v)
					}
				} else {
					k = value(k, "", runs)
				}
			}
		case strings.HasPrefix(w, "-") && w != "-":
			for j := 1; j < len(w); j++ {
				if strings.IndexByte("cCdDfop", w[j]) < 0 {
					continue
				}
				command = command || w[j] == 'c'
				k = value(k, w[j+1:], w[j] == 'c' || w[j] == 'C')
				break
			}
		default:
			script = true
		}
	}
	o.stdin = !command && !script
	return o
}

// feedsShell reports whether a command is a shell reading its commands
// from its input: what's piped or redirected into it runs.
func feedsShell(raw []string) (yes, unsure bool) {
	static := unwrap(staticWords(raw), true)
	off := len(raw) - len(static)
	if len(static) == 0 || !shells[strings.ToLower(filepath.Base(static[0]))] {
		return false, false
	}
	o := shellOptions(static, func(k int) word { return shellWord(raw[off+k]) })
	return o.stdin || o.unsure, o.unsure
}

// nestText adds the commands of a command line given as text.
func (sh *shell) nestText(text string) { sh.nest(word{text: text}) }

// nest adds the commands of a command line given as one word.
func (sh *shell) nest(v word) {
	if v.dynamic {
		sh.uncertain = true
		return
	}
	in := parseShell(v.text)
	sh.cmds = append(sh.cmds, in.cmds...)
	sh.uncertain = sh.uncertain || in.uncertain
	sh.stdinShell = sh.stdinShell || in.stdinShell
}

func binaryOp(op string) bool { return op == "&&" || op == "||" || op == "|" || op == "|&" }

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// substitutionEnd is where the $( at i ends, just past its ), and
// whether it does. Quotes, nested substitutions, backquotes and here-doc
// bodies inside it are skipped whole, so a quoted ) doesn't end it.
func substitutionEnd(s string, i int) (int, bool) {
	depth := 1
	arith := i+2 < len(s) && s[i+2] == '(' // $((…)): << is a shift
	var heredocs []heredoc                 // here-docs whose bodies come next
	for j := i + 2; j < len(s); {
		switch c := s[j]; {
		case c == '\\':
			j += 2
		case !arith && strings.HasPrefix(s[j:], "<<") && !strings.HasPrefix(s[j:], "<<<"):
			k := j + 2
			dash := k < len(s) && s[k] == '-'
			if dash {
				k++
			}
			for k < len(s) && (s[k] == ' ' || s[k] == '\t') {
				k++
			}
			from := k
			for k < len(s) && strings.IndexByte(" \t\n;&|()<>", s[k]) < 0 {
				k++
			}
			if h := hereDelimiter(s[from:k], dash); h.delim != "" {
				heredocs = append(heredocs, h)
			}
			j = k
		case c == '\n' && len(heredocs) > 0:
			j++
			for _, h := range heredocs {
				_, end, found := hereBody(s, j, h)
				if !found {
					return len(s), false
				}
				j = end
			}
			heredocs = nil
		case c == '\'':
			k := strings.IndexByte(s[j+1:], '\'')
			if k < 0 {
				return len(s), false
			}
			j += k + 2
		case c == '"':
			end, ok := doubleQuoteEnd(s, j)
			if !ok {
				return len(s), false
			}
			j = end
		case c == '`':
			end, ok := backquoteEnd(s, j)
			if !ok {
				return len(s), false
			}
			j = end
		case c == '$' && j+1 < len(s) && s[j+1] == '(':
			end, ok := substitutionEnd(s, j)
			if !ok {
				return len(s), false
			}
			j = end
		case c == '(':
			depth++
			j++
		case c == ')':
			depth--
			j++
			if depth == 0 {
				return j, true
			}
		default:
			j++
		}
	}
	return len(s), false
}

// inside is the text of a substitution or backquote from from to its
// closing character at end-1; all the rest when it isn't closed.
func inside(s string, from, end int, closed bool) string {
	if !closed {
		return s[from:]
	}
	return s[from : end-1]
}

// doubleQuoteEnd is where the " at i ends, just past its closing ", and
// whether it does.
func doubleQuoteEnd(s string, i int) (int, bool) {
	for j := i + 1; j < len(s); {
		switch c := s[j]; {
		case c == '\\':
			j += 2
		case c == '"':
			return j + 1, true
		case c == '`':
			end, ok := backquoteEnd(s, j)
			if !ok {
				return len(s), false
			}
			j = end
		case c == '$' && j+1 < len(s) && s[j+1] == '(':
			end, ok := substitutionEnd(s, j)
			if !ok {
				return len(s), false
			}
			j = end
		default:
			j++
		}
	}
	return len(s), false
}

// backquoteEnd is where the backquote at i ends, just past the closing
// one, and whether it does. Inside, only \` escapes it.
func backquoteEnd(s string, i int) (int, bool) {
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case '`':
			return j + 1, true
		}
	}
	return len(s), false
}
