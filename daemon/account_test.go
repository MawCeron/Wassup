package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/MawCeron/Wassup/daemon/ipc"
	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/types"
)

func TestOpenAccountsReusesStore(t *testing.T) {
	dir := t.TempDir()
	first, err := openAccounts(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	closeAccounts(first)
	if len(first) != 1 {
		t.Fatalf("got %d accounts in an empty data dir, want 1", len(first))
	}

	again, err := openAccounts(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer closeAccounts(again)
	if len(again) != 1 || again[0].id != first[0].id {
		t.Fatalf("reopen created a new account instead of reusing %s", first[0].id)
	}
	if got := again[0].info().State; got != ipc.ConnectionState_CONNECTION_STATE_LOGGED_OUT {
		t.Fatalf("unlinked account state = %v", got)
	}
}

// Removing Wassup from the phone's linked devices deletes the session, and
// linking again must work without restarting the daemon.
func TestLinkAfterRemovedFromPhone(t *testing.T) {
	ctx := context.Background()
	accounts, err := openAccounts(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer closeAccounts(accounts)
	a := accounts[0]
	session := a.client.Store
	jid := types.NewJID("5215500000000", types.DefaultUserServer)
	identity := &waAdv.ADVSignedDeviceIdentity{
		Details: []byte{1}, AccountSignature: make([]byte, 64),
		AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64),
	}
	session.ID = &jid
	session.Account = identity
	if err := session.Save(ctx); err != nil {
		t.Fatal(err)
	}
	if err := session.Delete(ctx); err != nil {
		t.Fatal(err)
	}

	a.loggedOut()
	if a.client.Store != session {
		t.Fatal("whatsmeow's other parts still point to the old session")
	}
	if session.Deleted || session.ID != nil || session.NoiseKey == nil {
		t.Fatalf("the session was not renewed: deleted %v, id %v", session.Deleted, session.ID)
	}
	if got := a.info().State; got != ipc.ConnectionState_CONNECTION_STATE_LOGGED_OUT {
		t.Fatalf("state = %v", got)
	}
	// Linking saves the renewed session.
	session.ID = &jid
	session.Account = identity
	if err := session.Save(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestVersionMatchesRelease(t *testing.T) {
	cargo, err := os.ReadFile("../ui/Cargo.toml")
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("\nversion = \"%d.%d.%d\"\n", version[0], version[1], version[2])
	if !strings.Contains(string(cargo), want) {
		t.Fatalf("version %v is not the one in ui/Cargo.toml", version)
	}
}
