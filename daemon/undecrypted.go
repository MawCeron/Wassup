package main

import (
	"sync"
	"time"
)

// undecryptedMax bounds how many failures are remembered; a burst larger than
// this on one connection is not expected.
const undecryptedMax = 1000

// undecrypted remembers when each message that failed to decrypt was sent. The
// sender delivers it again after our retry request, stamped with the time of
// that second delivery, so the first one tells the real time.
type undecrypted struct {
	mu   sync.Mutex
	sent map[string]time.Time
}

func undecryptedKey(chat, id string) string { return chat + "/" + id }

func (u *undecrypted) remember(chat, id string, sent time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.sent == nil || len(u.sent) >= undecryptedMax {
		u.sent = make(map[string]time.Time)
	}
	u.sent[undecryptedKey(chat, id)] = sent
}

// take returns the time a message was sent, if it failed to decrypt before,
// and forgets it.
func (u *undecrypted) take(chat, id string) (time.Time, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	key := undecryptedKey(chat, id)
	sent, ok := u.sent[key]
	delete(u.sent, key)
	return sent, ok
}
