package command

import (
	"slices"
	"testing"

	"wisp/pick"
)

func taskItem() *pick.Item {
	it := &pick.Item{Key: "ENG-1"}
	for _, w := range taskMembers() {
		it.Repos = append(it.Repos, pick.Repo{Workspace: w})
	}
	return it
}

func TestThePickerRemovesATaskWhole(t *testing.T) {
	if got, want := removeArgs(taskItem()), []string{"remove", "--force", "--task", "ENG-1"}; !slices.Equal(got, want) {
		t.Errorf("task: %q, want %q", got, want)
	}
	lone := &pick.Item{Key: "backend/feat", Repos: []pick.Repo{{Workspace: taskMembers()[0]}}}
	lone.Repos[0].Workspace.InTask = false
	if got, want := removeArgs(lone), []string{"remove", "--force", "backend/feat"}; !slices.Equal(got, want) {
		t.Errorf("lone workspace: %q, want %q", got, want)
	}
}

func TestThePickerRerunsSetupForEachRepoOfATask(t *testing.T) {
	if got, want := setupNames(taskItem()), []string{"backend/ENG-1", "frontend/ENG-1"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}
