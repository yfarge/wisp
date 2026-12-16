package skill

import (
	"strings"
	"testing"
)

func TestSkillNamesEveryAgentCommand(t *testing.T) {
	text := string(Text)
	for _, want := range []string{"wisp add --repos", "wisp setup --wait", "wisp about", "--brief", "wisp remove", "managed-by: wisp", "sub task", "wisp done"} {
		if !strings.Contains(text, want) {
			t.Errorf("the skill never says %q", want)
		}
	}
	if strings.Contains(strings.ToLower(text), "workspace") {
		t.Error("the skill says workspace; the word is retired")
	}
}
