package main

import (
	"context"
	"fmt"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestReactions(t *testing.T) {
	ctx := context.Background()
	accounts, err := openAccounts(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer closeAccounts(accounts)
	a := accounts[0]
	me := types.NewJID("5215511111111", types.DefaultUserServer)
	a.client.Store.ID = &types.JID{User: me.User, Device: 3, Server: types.DefaultUserServer}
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
	react := func(from types.JID, emoji string) {
		t.Helper()
		changed := a.onReaction(ctx, &events.Message{
			Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: from, IsGroup: true}, ID: "R" + from.User + emoji, Timestamp: at},
			Message: &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{
				Key: &waCommon.MessageKey{ID: proto.String("M")}, Text: proto.String(emoji),
			}},
		})
		if changed == nil || changed.MessageId != "M" {
			t.Fatalf("reaction gave %v", changed)
		}
	}
	react(ana, "❤️")
	react(bob, "👍")
	react(bob, "❤️") // Replaces bob's 👍.
	react(types.JID{User: me.User, Device: 7, Server: types.DefaultUserServer}, "😂")

	msgs, _ := a.listMessages(ctx, chat.String(), "", "", 0)
	got := msgs[0].Reactions
	if len(got) != 2 || got[0].Emoji != "❤️" || got[0].Count != 2 || got[0].Mine || got[1].Emoji != "😂" || !got[1].Mine {
		t.Fatalf("reactions %v; want ❤️×2 then 😂 mine", got)
	}
	react(ana, "") // Ana takes hers back.
	if r := a.reactionsChanged(ctx, chat.String(), "M").Reactions; len(r) != 2 || r[0].Count != 1 {
		t.Fatalf("after taking one back: %v", r)
	}
	if a.onReaction(ctx, &events.Message{Message: &waE2E.Message{Conversation: proto.String("x")}}) != nil {
		t.Fatal("a plain message was taken for a reaction")
	}
}

func TestReactionsOneReactionPerPersonAcrossLID(t *testing.T) {
	ctx := context.Background()
	accounts, err := openAccounts(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer closeAccounts(accounts)
	a := accounts[0]
	a.client.Store.ID = &types.JID{User: "5215511111111", Device: 3, Server: types.DefaultUserServer}
	chat := types.NewJID("120363000000000001", types.GroupServer)
	ana := types.NewJID("5215522222222", types.DefaultUserServer)
	anaLID := types.NewJID("999", types.HiddenUserServer)
	at := time.Unix(1_700_000_000, 0)
	if _, _, err := a.saveMessage(ctx, &events.Message{
		Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: ana, IsGroup: true}, ID: "M", Timestamp: at},
		Message: &waE2E.Message{Conversation: proto.String("hola")},
	}); err != nil {
		t.Fatal(err)
	}
	react := func(from types.JID, emoji string) {
		t.Helper()
		if changed := a.onReaction(ctx, &events.Message{
			Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: from, IsGroup: true}, ID: "R" + from.User + emoji, Timestamp: at},
			Message: &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{
				Key: &waCommon.MessageKey{ID: proto.String("M")}, Text: proto.String(emoji),
			}},
		}); changed == nil {
			t.Fatalf("reaction from %v was not taken", from)
		}
	}
	count := func() string {
		t.Helper()
		r := a.reactionsChanged(ctx, chat.String(), "M").Reactions
		s := ""
		for _, x := range r {
			s += fmt.Sprintf("%s=%d ", x.Emoji, x.Count)
		}
		return s
	}

	react(ana, "❤️")
	// Ana changes it on the phone, where her hidden id is known.
	a.client.Store.LIDs = knownLID{lid: anaLID, pn: ana}
	react(anaLID, "👍")
	if got := count(); got != "👍=1 " {
		t.Fatalf("after changing by hidden id: %q; want one 👍", got)
	}
	// And takes it back by hidden id.
	react(anaLID, "")
	if got := count(); got != "" {
		t.Fatalf("after taking it back by hidden id: %q; want none", got)
	}
}

func TestReplyContext(t *testing.T) {
	ctx := context.Background()
	accounts, err := openAccounts(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer closeAccounts(accounts)
	a := accounts[0]
	a.client.Store.ID = &types.JID{User: "5215511111111", Device: 3, Server: types.DefaultUserServer}
	chat := types.NewJID("5215522222222", types.DefaultUserServer)
	save := func(id string, fromMe bool, m *waE2E.Message) {
		t.Helper()
		sender := chat
		if fromMe {
			sender = *a.client.Store.ID
		}
		if _, _, err := a.saveMessage(ctx, &events.Message{
			Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsFromMe: fromMe}, ID: types.MessageID(id), Timestamp: time.Unix(1_700_000_000, 0)},
			Message: m,
		}); err != nil {
			t.Fatal(err)
		}
	}
	save("T", false, &waE2E.Message{Conversation: proto.String("¿vienes?")})
	save("P", true, &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("mira"), Mimetype: proto.String("image/jpeg")}})

	c, err := a.replyContext(ctx, chat.String(), "T")
	if err != nil || c.GetStanzaID() != "T" || c.GetParticipant() != chat.String() || c.GetQuotedMessage().GetConversation() != "¿vienes?" {
		t.Fatalf("reply to text: %v, %v", c, err)
	}
	c, err = a.replyContext(ctx, chat.String(), "P")
	if err != nil || c.GetParticipant() != "5215511111111@s.whatsapp.net" || c.GetQuotedMessage().GetImageMessage().GetCaption() != "mira" {
		t.Fatalf("reply to own photo: %v, %v", c, err)
	}
	if _, err := a.replyContext(ctx, chat.String(), "missing"); err == nil {
		t.Fatal("replied to a message that is not stored")
	}
	if q := quoteOf(&waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("sí"), ContextInfo: c}}); q.GetText() != "mira" {
		t.Fatalf("the sent reply quotes %v", q)
	}
}
