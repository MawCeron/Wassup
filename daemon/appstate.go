package main

import (
	"context"
	"errors"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
)

// appStateVersion is bumped whenever a new kind of app state entry is
// handled, so the next connection replays the whole app state once to
// learn what the phone already had.
const appStateVersion = "3" // 1: favorite stickers. 2: chat locks. 3: muted mentions of everyone.

// recoveryInterval is how long to wait before asking the phone again for
// the same collection, as a full sync that fails retries on every
// connection.
const recoveryInterval = 10 * time.Minute

// recoveries remembers when each collection was last asked of the phone.
type recoveries struct {
	mu    sync.Mutex
	asked map[appstate.WAPatchName]time.Time
}

// due says whether to ask for a collection now, and notes that it was.
func (r *recoveries) due(name appstate.WAPatchName, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if last, ok := r.asked[name]; ok && now.Sub(last) < recoveryInterval {
		return false
	}
	if r.asked == nil {
		r.asked = map[appstate.WAPatchName]time.Time{}
	}
	r.asked[name] = now
	return true
}

// resyncAppState replays the whole app state if this version has not yet.
// A collection that fails to verify is left to recoverAppState, which the
// AppStateSyncError event starts.
func (a *account) resyncAppState(ctx context.Context) {
	var done string
	a.db.QueryRowContext(ctx, `SELECT value FROM wassup_meta WHERE key = 'app_state_version'`).Scan(&done)
	if done == appStateVersion {
		return
	}
	for _, name := range appstate.AllPatchNames {
		if a.appStateReplayed(ctx, name) {
			continue
		}
		err := a.client.FetchAppState(ctx, name, true, false)
		if errors.Is(err, appstate.ErrMismatchingLTHash) {
			continue // Asked of the phone; the others still sync.
		} else if err != nil {
			a.log.Warn("app state resync", "patch", name, "err", err)
			return // Retried on the next connection.
		}
		// The AppStateSyncComplete event has marked it replayed.
	}
}

// recoverAppState asks the phone for a plain copy of a collection whose
// state on the server fails to verify, which fetching again cannot fix.
// whatsmeow applies the answer and emits its entries as on a full sync.
func (a *account) recoverAppState(ctx context.Context, name appstate.WAPatchName) {
	if !a.recoveries.due(name, time.Now()) {
		return
	}
	a.log.Warn("app state fails to verify, asking the phone for it", "patch", name)
	if _, err := a.client.SendPeerMessage(ctx, whatsmeow.BuildAppStateRecoveryRequest(name)); err != nil {
		a.log.Warn("app state recovery request", "patch", name, "err", err)
	}
}

// appStateReplayed says whether a collection was replayed whole since
// appStateVersion last changed.
func (a *account) appStateReplayed(ctx context.Context, name appstate.WAPatchName) bool {
	var done string
	a.db.QueryRowContext(ctx, `SELECT value FROM wassup_meta WHERE key = ?`,
		"app_state_version:"+string(name)).Scan(&done)
	return done == appStateVersion
}

// appStateReplayedWhole notes a collection replayed whole, by a full sync
// or a recovery, so the next connection does not throw it away with
// another full sync. Once all are, the app state is up to date.
func (a *account) appStateReplayedWhole(ctx context.Context, name appstate.WAPatchName) {
	_, err := a.db.ExecContext(ctx, `INSERT OR REPLACE INTO wassup_meta (key, value) VALUES (?, ?)`,
		"app_state_version:"+string(name), appStateVersion)
	if err != nil {
		a.log.Warn("app state version", "patch", name, "err", err)
		return
	}
	for _, name := range appstate.AllPatchNames {
		if !a.appStateReplayed(ctx, name) {
			return
		}
	}
	var favorites, locked int
	a.db.QueryRowContext(ctx, `SELECT count(*) FROM wassup_favorite_stickers`).Scan(&favorites)
	a.db.QueryRowContext(ctx, `SELECT count(*) FROM wassup_locked_chats`).Scan(&locked)
	a.log.Info("app state synced", "favorite_stickers", favorites, "locked_chat_ids", locked)
	a.db.ExecContext(ctx, `INSERT OR REPLACE INTO wassup_meta (key, value) VALUES ('app_state_version', ?)`, appStateVersion)
}
