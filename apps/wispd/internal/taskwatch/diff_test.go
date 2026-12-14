package taskwatch

import (
	"slices"
	"testing"

	"wisp/lib/wire"
)

func task(id, outcome string) wire.Task {
	return wire.Task{ID: id, Name: "feat-" + id, Session: "feat-" + id, Outcome: outcome}
}

func ids(ts []wire.Task) []string {
	var out []string
	for _, t := range ts {
		out = append(out, t.ID)
	}
	return out
}

func TestAChangeSendsOnlyTheRowsThatChanged(t *testing.T) {
	was := State{Tasks: []wire.Task{task("a", "x"), task("b", "x"), task("c", "x")}}
	now := State{Tasks: []wire.Task{task("a", "x"), task("b", "ship the importer"), task("c", "x")}}

	c := diff(was, now)

	if c == nil {
		t.Fatal("diff = nil, want b's row")
	}
	if len(c.Tasks) != 1 || c.Tasks[0].ID != "b" || c.Tasks[0].Outcome != "ship the importer" {
		t.Errorf("Tasks = %+v, want only b's new row", c.Tasks)
	}
	if len(c.Gone) != 0 {
		t.Errorf("Gone = %v, want none", c.Gone)
	}
	if want := []string{"a", "b", "c"}; !slices.Equal(c.Order, want) {
		t.Errorf("Order = %v, want %v", c.Order, want)
	}
	if c.Config != nil || c.Error != nil {
		t.Errorf("Config, Error = %v, %v; want neither", c.Config, c.Error)
	}
}

func TestARemovedTaskIsGone(t *testing.T) {
	was := State{Tasks: []wire.Task{task("a", ""), task("b", ""), task("c", "")}}
	now := State{Tasks: []wire.Task{task("a", ""), task("c", "")}}

	c := diff(was, now)

	if c == nil {
		t.Fatal("diff = nil, want b gone")
	}
	if len(c.Tasks) != 0 {
		t.Errorf("Tasks = %v, want none", ids(c.Tasks))
	}
	if !slices.Equal(c.Gone, []string{"b"}) {
		t.Errorf("Gone = %v, want [b]", c.Gone)
	}
	if want := []string{"a", "c"}; !slices.Equal(c.Order, want) {
		t.Errorf("Order = %v, want %v", c.Order, want)
	}
}

func TestOrderComesWithEveryChange(t *testing.T) {
	a, b := task("a", ""), task("b", "")

	t.Run("a new task", func(t *testing.T) {
		c := diff(State{Tasks: []wire.Task{a}}, State{Tasks: []wire.Task{b, a}})
		if c == nil || !slices.Equal(ids(c.Tasks), []string{"b"}) {
			t.Fatalf("diff = %+v, want b's row", c)
		}
		if want := []string{"b", "a"}; !slices.Equal(c.Order, want) {
			t.Errorf("Order = %v, want %v", c.Order, want)
		}
	})
	t.Run("only the order", func(t *testing.T) {
		c := diff(State{Tasks: []wire.Task{a, b}}, State{Tasks: []wire.Task{b, a}})
		if c == nil {
			t.Fatal("diff = nil, want the new order")
		}
		if len(c.Tasks) != 0 || len(c.Gone) != 0 {
			t.Errorf("Tasks, Gone = %v, %v; want none", ids(c.Tasks), c.Gone)
		}
		if want := []string{"b", "a"}; !slices.Equal(c.Order, want) {
			t.Errorf("Order = %v, want %v", c.Order, want)
		}
	})
	t.Run("only the error", func(t *testing.T) {
		c := diff(State{Tasks: []wire.Task{a, b}}, State{Tasks: []wire.Task{a, b}, Error: "boom"})
		if c == nil || c.Error == nil || *c.Error != "boom" {
			t.Fatalf("diff = %+v, want Error boom", c)
		}
		if want := []string{"a", "b"}; !slices.Equal(c.Order, want) {
			t.Errorf("Order = %v, want %v", c.Order, want)
		}
	})
	t.Run("no tasks left", func(t *testing.T) {
		c := diff(State{Tasks: []wire.Task{a}}, State{})
		if c == nil || c.Order == nil || len(c.Order) != 0 {
			t.Fatalf("diff = %+v, want an empty Order, not nil", c)
		}
	})
}

func TestDiffIsNilOnlyWhenNothingChanged(t *testing.T) {
	st := State{Tasks: []wire.Task{task("a", "x"), task("b", "y")}, Config: "bad toml", Error: "boom"}
	same := State{Tasks: []wire.Task{task("a", "x"), task("b", "y")}, Config: "bad toml", Error: "boom"}
	if c := diff(st, same); c != nil {
		t.Errorf("diff of equal states = %+v, want nil", c)
	}
	if c := diff(State{}, State{}); c != nil {
		t.Errorf("diff of two empty states = %+v, want nil", c)
	}

	config := same
	config.Config = ""
	c := diff(st, config)
	if c == nil || c.Config == nil || *c.Config != "" {
		t.Errorf("diff with the config fixed = %+v, want Config set to \"\"", c)
	}
	if c != nil && c.Error != nil {
		t.Errorf("Error = %q, want nil: it didn't change", *c.Error)
	}
}
