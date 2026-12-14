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

// FromSeq makes the qid of entity E for the row at place seq, written at
// at. The output is fixed by migration 22, which stores it as each old
// event's id: never change it.
//
// Bytes 0-5 hold at's Unix milliseconds, truncated; a time before 1970 or
// past the 48 bits uses the Unix epoch, so it never fails. The 74 bits a
// UUIDv7 leaves hold seq: its low 62 bits in the low 6 bits of byte 8 and
// bytes 9-15, its top 2 in byte 7. So two rows of one millisecond never
// share an id.
func FromSeq[E Entity](seq int64, at time.Time) Of[E] {
	return Of[E](fromSeq(entityName[E](), seq, at))
}

// FromEntitySeq is FromSeq of the entity named entity, for SQL, which
// names it as text. Migration 23 stores it as each old setup run's id, so
// its output is fixed too: never change it. It refuses a name that isn't
// an entity name.
func FromEntitySeq(entity string, seq int64, at time.Time) (Qid, error) {
	if !entityPattern.MatchString(entity) {
		return "", fmt.Errorf("not an entity name: %q", entity)
	}
	return fromSeq(entity, seq, at), nil
}

func fromSeq(entity string, seq int64, at time.Time) Qid {
	if ms := at.UnixMilli(); ms < 0 || ms > maxMillis {
		at = time.UnixMilli(0)
	}
	u := uint64(seq)
	var random [10]byte
	for i := 0; i < 7; i++ {
		random[9-i] = byte(u >> (8 * i))
	}
	random[2] = byte(u>>56) & 0x3f
	random[1] = byte(u >> 62)
	return Qid(fmt.Sprintf("qid::%s:%s", entity, newUUIDv7(at, random)))
}
