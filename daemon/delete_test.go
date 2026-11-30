package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestDeleteForMe(t *testing.T) {
	ctx := context.Background()
	accounts, err := openAccounts(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer closeAccounts(accounts)
	a := accounts[0]
	a.mediaDir = t.TempDir()
	chat := types.NewJID("5215522222222", types.DefaultUserServer)
	at := time.Unix(1_700_000_000, 0)
	photo := &waE2E.Message{ImageMessage: &waE2E.ImageMessage{FileSHA256: []byte{9, 9}, Mimetype: proto.String("image/jpeg")}}
	for _, id := range []string{"A", "B"} {
		if _, _, err := a.saveMessage(ctx, &events.Message{
			Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: id, Timestamp: at},
			Message: photo,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.setReaction(ctx, chat.String(), "A", chat.String(), "👍"); err != nil {
		t.Fatal(err)
	}
	file := a.mediaPath(photo)
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := a.deleteForMe(ctx, chat.String(), "A"); err != nil {
		t.Fatal(err)
	}
	msgs, _ := a.listMessages(ctx, chat.String(), "", "", 0)
	if len(msgs) != 1 || msgs[0].Id != "B" {
		t.Fatalf("messages after deleting A: %v", msgs)
	}
	if r, _ := a.reactions(ctx, chat.String(), []string{"A"}); len(r["A"]) != 0 {
		t.Fatalf("reactions of a removed message stayed: %v", r)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal("the file went while B still shows it")
	}
	if gone, err := a.removeMessage(ctx, chat.String(), "A"); gone || err != nil {
		t.Fatalf("removing a message that is not there gave %v, %v", gone, err)
	}
	if err := a.deleteForMe(ctx, chat.String(), "B"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); err == nil {
		t.Fatal("the file stayed after its last message went")
	}
}

func TestDeleteForEveryoneRefusals(t *testing.T) {
	ctx := context.Background()
	accounts, err := openAccounts(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer closeAccounts(accounts)
	a := accounts[0]
	chat := types.NewJID("5215522222222", types.DefaultUserServer)
	me := types.NewJID("5215511111111", types.DefaultUserServer)
	at := time.Unix(1_700_000_000, 0)
	store := func(id string, fromMe bool) {
		t.Helper()
		sender := chat
		if fromMe {
			sender = me
		}
		if _, _, err := a.saveMessage(ctx, &events.Message{
			Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsFromMe: fromMe}, ID: id, Timestamp: at},
			Message: &waE2E.Message{Conversation: proto.String("hola")},
		}); err != nil {
			t.Fatal(err)
		}
	}
	store("theirs", false)
	store("mine", true)
	store("gone", true)
	if err := a.markDeleted(ctx, chat.String(), "gone"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ id, want string }{
		{"theirs", "only your own"},
		{"gone", "already deleted"},
		{"missing", "no rows"},
		{"mine", "not connected"}, // Everything else passes, and the test has no server.
	} {
		_, err := a.deleteForEveryone(ctx, chat.String(), c.id)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("deleting %q for everyone gave %v; want an error with %q", c.id, err, c.want)
		}
	}
}
