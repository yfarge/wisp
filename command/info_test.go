package command

import "testing"

func TestNumberLineShowsThePortBlock(t *testing.T) {
	cases := map[int]string{0: "none yet (given at first setup)", 1: "1, ports 20010–20019", 4: "4, ports 20040–20049"}
	for n, want := range cases {
		if got := numberLine(n); got != want {
			t.Errorf("numberLine(%d) = %q, want %q", n, got, want)
		}
	}
}
