package api

import (
	"encoding/json"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"wisp/lib/domain-repo/permissions"
	"wisp/lib/wire"
)

var updateRoutes = flag.Bool("update-routes", false, "decide each call in the router's recorded answers again, and write wispd's answer and the settings it read")

// routerAnswers is the router's recorded answers: the calls its routing
// tests route, and wispd's answer to each, which those tests run.
var routerAnswers = filepath.Join("..", "..", "..", "..", "command", "testdata", "router-answers.json")

// recordedRoute is one call the router's routing tests route, and wispd's
// answer: as the router's tests write it (hook_route_test.go).
type recordedRoute struct {
	Name  string          `json:"name"`
	Event string          `json:"event"`
	Call  json.RawMessage `json:"call,omitempty"`
	Repos []struct {
		Name string `json:"name"`
		Dir  string `json:"dir"`
	} `json:"repos"`
	Settings   map[string]string `json:"settings,omitempty"`
	Unreadable bool              `json:"unreadable,omitempty"`
	Read       []string          `json:"read"`
	Answer     wire.RouterAnswer `json:"answer"`
}

// Each answer the router's tests run is wispd's: what permissions.Route
// decides of the call, with the task's worktrees and their settings, as
// the router route answers it (wire.NewRouterRepo), reading the settings
// recorded. With -update-routes, it writes them in.
func TestTheRoutersRecordedAnswersAreWispds(t *testing.T) {
	data, err := os.ReadFile(routerAnswers)
	if err != nil {
		t.Fatal(err)
	}
	var routes []recordedRoute
	if err := json.Unmarshal(data, &routes); err != nil {
		t.Fatal(err)
	}
	if len(routes) == 0 {
		t.Fatalf("%s records no call", routerAnswers)
	}
	for i := range routes {
		r := &routes[i]
		var read []string
		settings := func(dir string) ([]byte, error) {
			read = append(read, dir)
			if r.Unreadable {
				return nil, fs.ErrPermission
			}
			s, ok := r.Settings[dir]
			if !ok {
				return nil, fs.ErrNotExist
			}
			return []byte(s), nil
		}
		var repos []permissions.RepoDir
		for _, rd := range r.Repos {
			repos = append(repos, permissions.RepoDir{Name: rd.Name, Dir: rd.Dir})
		}
		var ans wire.RouterAnswer
		for _, rp := range permissions.Route(r.Event, r.Call, repos, settings) {
			ans.Repos = append(ans.Repos, wire.NewRouterRepo(rp.Name, rp.Dir, rp.Hooks, rp.Error, rp.Decision, rp.Rule))
		}
		if *updateRoutes {
			r.Answer, r.Read = ans, read
			continue
		}
		got, _ := json.Marshal(ans)
		want, _ := json.Marshal(r.Answer)
		if string(got) != string(want) || !slices.Equal(read, r.Read) {
			t.Errorf("%s: wispd answers %s, reading %q; recorded %s, reading %q", r.Name, got, read, want, r.Read)
		}
	}
	if *updateRoutes {
		out, err := json.MarshalIndent(routes, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(routerAnswers, append(out, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
