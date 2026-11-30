package main

import (
	"context"
	"os"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestEditAndDelete(t *testing.T) {
	ctx := context.Background()
	accounts, err := openAccounts(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer closeAccounts(accounts)
	a := accounts[0]
	chat := types.NewJID("120363000000000001", types.GroupServer)
	ana := types.NewJID("5215522222222", types.DefaultUserServer)
	bob := types.NewJID("5215533333333", types.DefaultUserServer)
	at := time.Unix(1_700_000_000, 0)
	if _, _, err := a.saveMessage(ctx, &events.Message{
		Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: ana, IsGroup: true}, ID: "M", Timestamp: at},
		Message: &waE2E.Message{Conversation: proto.String("hola")},
	}); err != nil {
		t.Fatal(err)
	}
	change := func(from types.JID, kind waE2E.ProtocolMessage_Type, edited *waE2E.Message) *events.Message {
		return &events.Message{
			Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: from, IsGroup: true}, ID: "X", Timestamp: at},
			Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
				Key: &waCommon.MessageKey{ID: proto.String("M")}, Type: kind.Enum(), EditedMessage: edited,
			}},
		}
	}
	edit := waE2E.ProtocolMessage_MESSAGE_EDIT
	revoke := waE2E.ProtocolMessage_REVOKE

	if m, isRevision, err := a.revision(ctx, change(bob, edit, &waE2E.Message{Conversation: proto.String("ya no")})); !isRevision || m != nil || err != nil {
		t.Fatalf("an edit by someone else gave %v, %v, %v; want it ignored", m, isRevision, err)
	}
	m, isRevision, err := a.revision(ctx, change(ana, edit, &waE2E.Message{Conversation: proto.String("hola, mundo")}))
	if err != nil || !isRevision || m == nil || m.Text != "hola, mundo" || !m.Edited || m.Deleted {
		t.Fatalf("edit gave %v, %v, %v", m, isRevision, err)
	}
	if _, isRevision, _ := a.revision(ctx, &events.Message{Message: &waE2E.Message{Conversation: proto.String("hi")}}); isRevision {
		t.Fatal("a plain message was taken for a revision")
	}
	if m, _, _ := a.revision(ctx, change(bob, revoke, nil)); m != nil {
		t.Fatalf("a deletion by someone else gave %v", m)
	}
	m, _, err = a.revision(ctx, change(ana, revoke, nil))
	if err != nil || m == nil || m.Text != "" || !m.Deleted {
		t.Fatalf("deletion gave %v, %v", m, err)
	}
	if m, _, _ := a.revision(ctx, change(ana, edit, &waE2E.Message{Conversation: proto.String("de nuevo")})); m != nil && m.Text != "" {
		t.Fatalf("a deleted message was edited back: %v", m)
	}
	chats, _ := a.listChats(ctx)
	if len(chats) != 1 || chats[0].LastMessage != tr("This message was deleted") {
		t.Fatalf("chat preview %q after the deletion", chats[0].LastMessage)
	}
}

func TestDeletingRemovesItsFiles(t *testing.T) {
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
	photo := func() *waE2E.Message {
		return &waE2E.Message{ImageMessage: &waE2E.ImageMessage{FileSHA256: []byte{7, 7, 7}, Mimetype: proto.String("image/jpeg")}}
	}
	save := func(id string) {
		t.Helper()
		if _, _, err := a.saveMessage(ctx, &events.Message{
			Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: id, Timestamp: at},
			Message: photo(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	revoke := func(id string) {
		t.Helper()
		_, _, err := a.revision(ctx, &events.Message{
			Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: "X" + id, Timestamp: at},
			Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
				Key: &waCommon.MessageKey{ID: proto.String(id)}, Type: waE2E.ProtocolMessage_REVOKE.Enum(),
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	file := a.mediaPath(photo())
	if err := os.WriteFile(file, []byte("jpeg"), 0o600); err != nil {
		t.Fatal(err)
	}
	exists := func() bool { _, err := os.Stat(file); return err == nil }

	save("A")
	save("B") // The same file, in another message.
	revoke("A")
	if !exists() {
		t.Fatal("the file went while another message still shows it")
	}
	revoke("B")
	if exists() {
		t.Fatal("the file stayed after the last message with it was deleted")
	}
}
