// Package skill holds the wisp skill that teaches agents how to use wisp.
package skill

import _ "embed"

// Text is the skill's SKILL.md, installed by `wisp install-hooks`.
//
//go:embed SKILL.md
var Text []byte
