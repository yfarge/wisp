package taskhook

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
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
//   - a bare tool name takes every call of that tool.
//
// Relative paths in the call resolve against repoDir.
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
// decided: "permissions.deny: Bash(rm *)".
func (p Permissions) decide(tool string, ti map[string]any, cwd, repoDir string) (string, string) {
	for _, l := range []struct {
		kind  string
		rules []string
	}{{"deny", p.Deny}, {"ask", p.Ask}} {
		if r := strictMatch(l.rules, l.kind == "deny", tool, ti, cwd, repoDir); r != "" {
			return l.kind, "permissions." + l.kind + ": " + r
		}
	}
	if r := allowMatch(p.Allow, tool, ti, cwd, repoDir); r != "" {
		return "allow", "permissions.allow: " + r
	}
	return "", ""
}

// rule is one permission rule taken apart: Bash(npm run *) is Bash with
// the specifier "npm run *"; a bare Bash has none.
type rule struct {
	text, tool, spec string
	bare             bool
}

func parseRule(text string) (rule, bool) {
	t := strings.TrimSpace(text)
	open := strings.IndexByte(t, '(')
	if open < 0 {
		return rule{text: t, tool: t, bare: true}, validToolName.MatchString(t)
	}
	if !strings.HasSuffix(t, ")") {
		return rule{}, false
	}
	r := rule{text: t, tool: t[:open], spec: strings.TrimSpace(t[open+1 : len(t)-1])}
	if !validToolName.MatchString(r.tool) {
		return rule{}, false
	}
	if r.spec == "*" && r.tool == "Bash" {
		r.bare, r.spec = true, ""
	}
	return r, true
}

var validToolName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

var (
	editTools = []string{"Edit", "Write", "MultiEdit", "NotebookEdit"}
	readTools = []string{"Read", "NotebookRead", "Grep", "Glob", "LS"}
)

// covers reports whether a rule's tool name takes tool: its own name, and
// Edit and Read for their families.
func covers(ruleTool, tool string) bool {
	switch {
	case ruleTool == tool:
		return true
	case ruleTool == "Edit":
		return slices.Contains(editTools, tool)
	case ruleTool == "Read":
		return slices.Contains(readTools, tool)
	}
	return false
}

// strictMatch is the deny or ask rule that takes the call, if any.
func strictMatch(list []string, deny bool, tool string, ti map[string]any, cwd, repoDir string) string {
	if tool == "Bash" {
		command, _ := ti["command"].(string)
		cmds := parseShell(command).cmds
		for _, text := range list {
			r, ok := parseRule(text)
			if !ok || r.tool != "Bash" {
				continue
			}
			if r.bare {
				return r.text
			}
			for _, c := range cmds {
				for _, words := range [][]string{c.words, unwrap(c.words, true)} {
					if bashMatches(r.spec, strings.Join(words, " ")) {
						return r.text
					}
				}
			}
		}
		return ""
	}

	path := toolPath(tool, ti, cwd)
	// Path rules relative to the folder can be carved out of by a later
	// !pattern in the same list; anchored ones can't.
	var relRule string
	relViaDir := false
	for _, text := range list {
		r, ok := parseRule(text)
		if !ok {
			continue
		}
		applies := covers(r.tool, tool) ||
			(deny && r.tool == "Read" && slices.Contains([]string{"Edit", "Write", "MultiEdit"}, tool))
		if !applies {
			continue
		}
		if r.bare {
			return r.text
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
			return r.text
		}
		relRule, relViaDir = r.text, via
	}
	return relRule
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
// repo. A command with parts no rule can vouch for (subshells,
// substitutions, here-docs, loops, a file it writes or reads by a
// redirect) isn't approved.
func allowBash(rs []rule, command, cwd, repoDir string) string {
	sh := parseShell(command)
	if sh.complex || len(sh.cmds) == 0 {
		return ""
	}
	first := ""
	dir, moved, git := cwd, false, false
	for _, c := range sh.cmds {
		if len(c.redirs) > 0 {
			return ""
		}
		words := unwrap(c.words, false)
		if len(words) > 0 && words[0] == "git" {
			git = true
		}
		used := ""
		for _, r := range rs {
			if strings.Contains(r.spec, "*") && runsOtherCommands(words) {
				continue // a wildcard can't approve what it would run
			}
			if bashMatches(r.spec, strings.Join(c.words, " ")) || bashMatches(r.spec, strings.Join(words, " ")) {
				used = r.text
				break
			}
		}
		if len(words) > 0 && words[0] == "cd" {
			to, ok := cdTarget(words, dir)
			if !ok {
				return ""
			}
			if to != realPath(dir) {
				moved = true
			}
			dir = to
			if used == "" && within(to, realPath(repoDir)) {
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

// cdTarget is where `cd <dir>` goes from dir, symlinks resolved; not ok
// for a cd whose target it can't know.
func cdTarget(words []string, dir string) (string, bool) {
	if len(words) != 2 {
		return "", false
	}
	to, ok := plainWord(words[1])
	if !ok || to == "" || to == "-" || strings.ContainsAny(to, "~$*?[") {
		return "", false
	}
	if !filepath.IsAbs(to) {
		to = filepath.Join(dir, to)
	}
	return realPath(to), true
}

// plainWord is a word with its quotes taken out, when it has nothing for
// the shell to expand.
func plainWord(w string) (string, bool) {
	if len(w) >= 2 && w[0] == '\'' && w[len(w)-1] == '\'' && !strings.Contains(w[1:len(w)-1], "'") {
		return w[1 : len(w)-1], true
	}
	if len(w) >= 2 && w[0] == '"' && w[len(w)-1] == '"' {
		w = w[1 : len(w)-1]
	}
	if strings.ContainsAny(w, "'\"\\$`") {
		return "", false
	}
	return w, true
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
// and a bare xargs; with assignments, leading VAR=value too (a deny
// matches past any assignment; an allow past none, here).
func unwrap(words []string, assignments bool) []string {
	for len(words) > 0 {
		w := words[0]
		if assignments && assignment.MatchString(w) {
			words = words[1:]
			continue
		}
		rest := words[1:]
		switch w {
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
		default:
			return words
		}
		words = rest
	}
	return words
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
	switch words[0] {
	case "watch", "setsid", "ionice", "flock":
		return true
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
	key := pathTools[tool]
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
	re, err := globRegexp(strings.Join(segs[fixed:], "/"))
	if err != nil {
		return false, false
	}
	for _, d := range uniq(dir, realPath(dir)) {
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
// * and ? stay within a folder, ** crosses folders, [..] is a class.
func globRegexp(glob string) (*regexp.Regexp, error) {
	var b strings.Builder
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
	words, redirs []string
}

// shell is a command line taken apart. complex marks parts no rule can
// vouch for: subshells, substitutions, here-docs, control flow, an
// unclosed quote, an operator with nothing after it.
type shell struct {
	cmds    []shellCmd
	complex bool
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
	var heredocs []string // delimiters of here-docs whose bodies come next

	endWord := func() {
		if !inWord {
			return
		}
		w := word.String()
		word.Reset()
		inWord = false
		if redirect == "<<" {
			// A here-doc: its body, from the next line, is text.
			d := strings.TrimPrefix(w, "-")
			if u, ok := plainWord(d); ok {
				d = u
			} else {
				d = strings.Trim(d, `'"`)
			}
			heredocs = append(heredocs, d)
			redirect = ""
			return
		}
		if redirect != "" {
			dup := strings.HasSuffix(redirect, "&") && (w == "-" || allDigits(w))
			if !dup && w != "/dev/null" {
				cur.redirs = append(cur.redirs, w)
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
		if len(cur.words) == 0 && len(cur.redirs) == 0 {
			if binaryOp(op) || (op == "" && binaryOp(lastOp)) {
				sh.complex = true // `&& x`, `x &&`
			}
		} else {
			sh.addCmd(cur)
		}
		cur = shellCmd{}
		if op != "" {
			lastOp = op
		}
	}
	nested := func(inner string) {
		sh.complex = true
		in := parseShell(inner)
		sh.cmds = append(sh.cmds, in.cmds...)
	}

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
				sh.complex = true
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
					inner, end := backquoted(s, j)
					nested(inner)
					j = end
					continue
				case s[j] == '$' && j+1 < len(s) && s[j+1] == '(':
					inner, end := substitution(s, j)
					nested(inner)
					j = end
					continue
				}
				j++
			}
			if j >= len(s) {
				sh.complex = true
				j = len(s) - 1
			}
			word.WriteString(s[i : j+1])
			inWord = true
			i = j + 1
		case c == '$' && i+1 < len(s) && s[i+1] == '(':
			inner, end := substitution(s, i)
			nested(inner)
			word.WriteString(s[i:end])
			inWord = true
			i = end
		case c == '`':
			inner, end := backquoted(s, i)
			nested(inner)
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
				for _, d := range heredocs {
					for i < len(s) {
						line, _, _ := strings.Cut(s[i:], "\n")
						i += len(line) + 1
						if strings.TrimLeft(line, "\t") == d {
							break
						}
					}
				}
				i = min(i, len(s))
				heredocs = nil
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
			i++
		case c == '>' || c == '<':
			if inWord && allDigits(word.String()) {
				word.Reset() // 2> names a descriptor, not a word
				inWord = false
			}
			endWord()
			j := i + 1
			for j < len(s) && strings.IndexByte("<>&|", s[j]) >= 0 && j-i < 3 {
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
	return sh
}

// addCmd adds a simple command, taking off the shell's keywords: a loop
// or a condition can't be vouched for, but the commands in it are still
// seen.
func (sh *shell) addCmd(c shellCmd) {
keywords:
	for len(c.words) > 0 {
		switch c.words[0] {
		case "if", "then", "else", "elif", "while", "until", "do", "!", "{":
			sh.complex = true
			c.words = c.words[1:]
		case "fi", "done", "esac", "}", "for", "case", "select", "function":
			sh.complex = true
			return
		default:
			break keywords
		}
	}
	if len(c.words) > 0 || len(c.redirs) > 0 {
		sh.cmds = append(sh.cmds, c)
	}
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

// substitution is the text inside the $( at i, and where it ends.
func substitution(s string, i int) (string, int) {
	depth := 0
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return s[i+2 : j], j + 1
			}
		}
	}
	return s[i+2:], len(s)
}

// backquoted is the text inside the backquote at i, and where it ends.
func backquoted(s string, i int) (string, int) {
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case '`':
			return s[i+1 : j], j + 1
		}
	}
	return s[i+1:], len(s)
}
