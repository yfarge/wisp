package qid

import (
	"crypto/rand"
	"encoding/base32"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"
)

// Qid is a typed id of the form qid::<entity>:<uuidv7>.
type Qid string

var qidPattern = regexp.MustCompile(`^qid::([a-z][a-z0-9_]*):([0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12})$`)

// Parse accepts one spelling of a qid and refuses everything else.
func Parse(s string) (Qid, error) {
	if !qidPattern.MatchString(s) {
		return "", fmt.Errorf("not a qid: %q", s)
	}
	return Qid(s), nil
}

// Entity returns the entity name, or "" when q isn't a qid.
func (q Qid) Entity() string {
	m := qidPattern.FindStringSubmatch(string(q))
	if m == nil {
		return ""
	}
	return m[1]
}

// UUID returns the qid's UUID, or the zero UUID when q isn't a qid.
func (q Qid) UUID() uuid.UUID {
	m := qidPattern.FindStringSubmatch(string(q))
	if m == nil {
		return uuid.Nil
	}
	return uuid.MustParse(m[2])
}

// Time returns the UUID's milliseconds in UTC.
func (q Qid) Time() time.Time {
	u := q.UUID()
	var ms int64
	for _, b := range u[:6] {
		ms = ms<<8 | int64(b)
	}
	return time.UnixMilli(ms).UTC()
}

// displayAlphabet is a display id's: lowercase base32.
const displayAlphabet = "abcdefghijklmnopqrstuvwxyz234567"

// displayEncoding is lowercase base32; 5 bytes make exactly 8 characters.
var displayEncoding = base32.NewEncoding(displayAlphabet).WithPadding(base32.NoPadding)

// displayIDPattern is a display id: 8 characters of displayAlphabet.
var displayIDPattern = regexp.MustCompile(`^[a-z2-7]{8}$`)

// IsDisplayID reports whether s has a display id's form, as DisplayID and
// NewDisplayID make them: 8 lowercase base32 characters.
func IsDisplayID(s string) bool { return displayIDPattern.MatchString(s) }

// DisplayID returns the base32 of the UUID's last 5 bytes, or "" when q isn't a qid.
func (q Qid) DisplayID() string {
	if qidPattern.FindStringSubmatch(string(q)) == nil {
		return ""
	}
	u := q.UUID()
	return displayEncoding.EncodeToString(u[11:])
}

// newUUIDv7 builds a UUIDv7 of now's millisecond. Bytes 6-15 come from random,
// with the version and variant bits written over them.
func newUUIDv7(now time.Time, random [10]byte) uuid.UUID {
	var u uuid.UUID
	ms := uint64(now.UnixMilli())
	for i := 0; i < 6; i++ {
		u[i] = byte(ms >> (8 * (5 - i)))
	}
	copy(u[6:], random[:])
	u[6] = u[6]&0x0f | 0x70
	u[8] = u[8]&0x3f | 0x80
	return u
}

func randomBytes() [10]byte {
	var b [10]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return b
}

// NewDisplayID returns a short random id: 8 lowercase base32 characters. It now
// only names setup logs; qids carry their own display ids.
func NewDisplayID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	for i := range b {
		b[i] = displayAlphabet[int(b[i])%len(displayAlphabet)]
	}
	return string(b)
}
