package probe

import "testing"

func TestOutcomeString(t *testing.T) {
	for o, want := range map[Outcome]string{
		Unknown:     "unknown",
		Happened:    "happened",
		NotHappened: "not happened",
		Outcome(9):  "Outcome(9)",
	} {
		if got := o.String(); got != want {
			t.Errorf("Outcome(%d).String() = %q, want %q", int(o), got, want)
		}
	}
	var zero Outcome
	if zero != Unknown {
		t.Errorf("the zero Outcome is %v, want unknown", zero)
	}
}
