package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"wisp/lib/domain-repo/permissions"
)

// RouterTimeout is how long Claude Code gives the router, in seconds. The
// router runs the repos' hooks one after another, each within its own
// timeout (600s by default), so it gets longer than any one of them:
// Claude Code killing the router would let the call through unchecked.
const RouterTimeout = 1800

// TaskSettings is <task>/.claude/settings.json: base (the [task] settings
// file, may be nil) plus one router entry, matcher "*", for each event the
// router is registered for (permissions.ToolEvents, the ones about a tool
// call, which can be routed to a repo), running exe's _hook. The base's
// keys keep their order, and its own hooks stay ahead of the router.
func TaskSettings(base []byte, exe string) ([]byte, error) {
	obj, err := readObject(base)
	if err != nil {
		return nil, err
	}
	hooks, err := readObject(obj.get("hooks"))
	if err != nil {
		return nil, fmt.Errorf("hooks: %w", err)
	}
	for _, event := range permissions.ToolEvents {
		var groups []json.RawMessage
		if raw := hooks.get(event); raw != nil {
			if err := json.Unmarshal(raw, &groups); err != nil {
				return nil, fmt.Errorf("hooks.%s: %w", event, err)
			}
		}
		router, err := json.Marshal(map[string]any{
			"matcher": "*",
			"hooks": []any{map[string]any{
				"type":    "command",
				"command": shellQuote(exe) + " _hook " + event,
				"timeout": RouterTimeout,
			}},
		})
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(append(groups, router))
		if err != nil {
			return nil, err
		}
		hooks.set(event, raw)
	}
	raw, err := hooks.marshal()
	if err != nil {
		return nil, err
	}
	obj.set("hooks", raw)
	compact, err := obj.marshal()
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, compact, "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// object is a JSON object that keeps its keys' order.
type object struct {
	keys   []string
	values map[string]json.RawMessage
}

// readObject reads a JSON object; nothing (or only spaces) is an empty one.
func readObject(data []byte) (*object, error) {
	o := &object{values: map[string]json.RawMessage{}}
	if len(bytes.TrimSpace(data)) == 0 {
		return o, nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, fmt.Errorf("not a JSON object")
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		k, _ := t.(string)
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		o.set(k, raw)
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	return o, nil
}

func (o *object) get(k string) json.RawMessage { return o.values[k] }

func (o *object) set(k string, v json.RawMessage) {
	if _, ok := o.values[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.values[k] = v
}

func (o *object) marshal() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		b.Write(kb)
		b.WriteByte(':')
		if err := json.Compact(&b, o.values[k]); err != nil {
			return nil, err
		}
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// WriteTaskSettings writes the task folder's .claude/settings.json: the
// [task] settings file at base ("" for none), applied to every task, and
// the router that runs each repo's hooks for work in that repo, which runs
// exe (TaskSettings). It replaces what's there, a link from an older wisp
// included (the link goes, not what it points at). Anything it can't do is
// a warning on w.
func WriteTaskSettings(base, folder, exe string, w io.Writer) {
	var raw []byte
	if base != "" {
		b, err := os.ReadFile(base)
		if err != nil {
			fmt.Fprintf(w, "wisp: warning: [task] settings: %v; the task's settings have only the hook router\n", err)
		}
		raw = b
	}
	data, err := TaskSettings(raw, exe)
	if err != nil && raw != nil {
		fmt.Fprintf(w, "wisp: warning: [task] settings %s: %v; the task's settings have only the hook router\n", base, err)
		data, err = TaskSettings(nil, exe)
	}
	if err != nil {
		fmt.Fprintf(w, "wisp: warning: the task's settings: %v\n", err)
		return
	}
	path := filepath.Join(folder, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		fmt.Fprintf(w, "wisp: warning: writing %s: %v\n", path, err)
		return
	}
	// Written beside it and renamed over it: a rename replaces a link
	// itself, and Claude Code never reads half a file.
	tmp := path + ".wisp-tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		fmt.Fprintf(w, "wisp: warning: writing %s: %v\n", path, err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		fmt.Fprintf(w, "wisp: warning: writing %s: %v\n", path, err)
	}
}
