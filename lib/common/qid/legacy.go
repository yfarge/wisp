package qid

import (
	"fmt"
	"regexp"
	"time"
)

var entityPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// maxMillis is the latest time a UUIDv7's 48-bit timestamp holds.
const maxMillis = 1<<48 - 1

// FromLegacy maps an old 8-character id to its qid. The output is fixed by
// migration 16: never change it.
//
// Bytes 0-5 hold at's Unix milliseconds, truncated. The id decodes from base32
// to 5 bytes, which fill bytes 6-15 twice. The version and variant bits then
// overwrite the high nibble of byte 6 and the top 2 bits of byte 8, so bytes
// 11-15 stay whole and DisplayID gives the id back.
//
// A qid of entity comes back unchanged. It refuses an entity that isn't a
// qid's entity name, and a time before 1970 or past the 48 bits.
func FromLegacy(entity, id string, at time.Time) (Qid, error) {
	if !entityPattern.MatchString(entity) {
		return "", fmt.Errorf("not an entity name: %q", entity)
	}
	if q, err := Parse(id); err == nil && q.Entity() == entity {
		return q, nil
	}
	if ms := at.UnixMilli(); ms < 0 || ms > maxMillis {
		return "", fmt.Errorf("time out of a qid's range: %s", at.UTC().Format(time.RFC3339Nano))
	}
	if len(id) != 8 {
		return "", fmt.Errorf("not a display id or %s qid: %q", entity, id)
	}
	b, err := displayEncoding.DecodeString(id)
	if err != nil || len(b) != 5 {
		return "", fmt.Errorf("not a display id or %s qid: %q", entity, id)
	}
	var random [10]byte
	copy(random[:5], b)
	copy(random[5:], b)
	return Qid(fmt.Sprintf("qid::%s:%s", entity, newUUIDv7(at, random))), nil
}
