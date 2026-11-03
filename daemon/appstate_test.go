package main

import (
	"context"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/appstate"
)

func TestRecoveriesDue(t *testing.T) {
	var r recoveries
	now := time.Unix(1_700_000_000, 0)
	if !r.due(appstate.WAPatchRegularLow, now) {
		t.Fatal("first request not due")
	}
	if r.due(appstate.WAPatchRegularLow, now.Add(time.Minute)) {
		t.Fatal("asked again right away")
	}
	if !r.due(appstate.WAPatchRegular, now.Add(time.Minute)) {
		t.Fatal("another collection held back")
	}
	if !r.due(appstate.WAPatchRegularLow, now.Add(recoveryInterval)) {
		t.Fatal("not asked again after the interval")
	}
}

// A collection recovered from the phone counts as replayed, so the next
// connection does not drop it with another full sync, and the app state is
// up to date once every collection is.
func TestAppStateReplayedWhole(t *testing.T) {
	ctx := context.Background()
	accounts, err := openAccounts(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer closeAccounts(accounts)
	a := accounts[0]
	upToDate := func() bool {
		var done string
		a.db.QueryRowContext(ctx, `SELECT value FROM wassup_meta WHERE key = 'app_state_version'`).Scan(&done)
		return done == appStateVersion
	}

	for _, name := range appstate.AllPatchNames {
		if name != appstate.WAPatchRegularLow {
			a.appStateReplayedWhole(ctx, name)
		}
	}
	if a.appStateReplayed(ctx, appstate.WAPatchRegularLow) {
		t.Fatal("regular_low replayed before it was")
	}
	if !a.appStateReplayed(ctx, appstate.WAPatchRegular) {
		t.Fatal("regular not replayed")
	}
	if upToDate() {
		t.Fatal("up to date with regular_low missing")
	}
	a.appStateReplayedWhole(ctx, appstate.WAPatchRegularLow)
	if !upToDate() {
		t.Fatal("not up to date with every collection replayed")
	}
}
