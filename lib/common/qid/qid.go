package qid

import "crypto/rand"

// NewDisplayID returns a short random id: 8 lowercase base32 characters. Ids are
// for machines (tmux options, rows); names are for people.
func NewDisplayID() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz234567"
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}
