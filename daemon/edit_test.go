package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestEditMessageRefusals(t *testing.T) {
	ctx := context.Background()
	accounts, err := openAccounts(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer closeAccounts(accounts)
	a := accounts[0]
	chat := types.NewJID("5215522222222", types.DefaultUserServer)
	me := types.NewJID("5215511111111", types.DefaultUserServer)
	store := func(id string, fromMe bool, sent time.Time, content *waE2E.Message) {
		t.Helper()
		sender := chat
		if fromMe {
			sender = me
		}
		if _, _, err := a.saveMessage(ctx, &events.Message{
			Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsFromMe: fromMe}, ID: id, Timestamp: sent},
			Message: content,
		}); err != nil {
			t.Fatal(err)
		}
	}
	text := &waE2E.Message{Conversation: proto.String("hola")}
	now := time.Now()
	store("theirs", false, now, text)
	store("old", true, now.Add(-whatsmeow.EditWindow-time.Minute), text)
	store("photo", true, now, &waE2E.Message{ImageMessage: &waE2E.ImageMessage{FileSHA256: []byte{1}, Mimetype: proto.String("image/jpeg")}})
	store("fresh", true, now, text)
	for _, c := range []struct{ id, text, want string }{
		{"fresh", "", "empty"},
		{"theirs", "x", "only your own"},
		{"old", "x", "no longer"},
		{"photo", "x", "only text"},
		{"missing", "x", "no rows"},
		{"fresh", "x", "not connected"}, // Everything else passes, and the test has no server.
	} {
		_, err := a.editMessage(ctx, chat.String(), c.id, c.text, nil)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("edit of %q gave %v; want an error with %q", c.id, err, c.want)
		}
	}
}
