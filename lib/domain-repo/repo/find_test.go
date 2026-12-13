package repo

import "testing"

func TestFindRepoTriesHereThenBesideItThenRecords(t *testing.T) {
	isRepo := func(p string) bool { return p == "/code/backend" || p == "/code/frontend" || p == "/other/tools" }
	known := map[string]string{"tools": "/other/tools"}
	cases := map[string]string{"backend": "/code/backend", "frontend": "/code/frontend", "tools": "/other/tools"}
	for name, want := range cases {
		if got, err := Find(name, "/code/backend", nil, known, isRepo); err != nil || got != want {
			t.Errorf("Find(%q) = %q, %v; want %q", name, got, err, want)
		}
	}
	if _, err := Find("cdk", "/code/backend", nil, known, isRepo); err == nil {
		t.Error("found a repo that isn't anywhere")
	}
	if got, _ := Find("tools", "", nil, known, isRepo); got != "/other/tools" {
		t.Errorf("outside a repo: %q", got)
	}
}

func TestFindRepoBesideATaskMembersMainCheckout(t *testing.T) {
	isRepo := func(p string) bool { return p == "/src/frontend" }
	got, err := Find("frontend", "", []string{"/src/backend"}, nil, isRepo)
	if err != nil || got != "/src/frontend" {
		t.Errorf("findRepo = %q, %v; want /src/frontend", got, err)
	}
}

func TestFindRepoSaysWhereItLooked(t *testing.T) {
	isRepo := func(string) bool { return false }
	_, err := Find("frontend", "/code/backend", []string{"/code/backend", "/more/api"}, nil, isRepo)
	want := "can't find the frontend repo: looked beside /code, /more"
	if err == nil || err.Error() != want {
		t.Errorf("error = %v; want %q", err, want)
	}
}
