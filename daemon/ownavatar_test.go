package main

import (
	"testing"
	"time"
)

func TestOwnAvatarIsKeptInTheMeta(t *testing.T) {
	ctx := t.Context()
	accounts, err := openAccounts(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer closeAccounts(accounts)
	a := accounts[0]
	if id, checked := a.ownAvatar(ctx); id != "" || checked.UnixMilli() != 0 {
		t.Fatalf("a new account has avatar %q checked %v", id, checked)
	}
	if _, err := a.db.ExecContext(ctx, `INSERT INTO wassup_meta (key, value) VALUES (?, ?)`, ownAvatarKey, "1234|1700000000000"); err != nil {
		t.Fatal(err)
	}
	id, checked := a.ownAvatar(ctx)
	if id != "1234" || !checked.Equal(time.UnixMilli(1_700_000_000_000)) {
		t.Fatalf("avatar %q checked %v", id, checked)
	}
	// Nothing is cached for it, and an unlinked account has no id to name a file by.
	if path := a.ownAvatarPath(ctx); path != "" {
		t.Fatalf("path %q without a file", path)
	}
}
