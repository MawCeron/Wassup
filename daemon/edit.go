package main

import (
	"context"
	"errors"
	"time"

	"github.com/MawCeron/Wassup/daemon/ipc"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// editMessage sends a new text for one of the user's own messages and applies
// it here. WhatsApp only takes the edit for a while after sending.
func (a *account) editMessage(ctx context.Context, chat, id, text string, mentioned []string) (*ipc.Message, error) {
	if text == "" {
		return nil, errors.New("empty message")
	}
	var fromMe, deleted bool
	var sentMs int64
	var quoteBlob, mediaBlob []byte
	var everyone string
	err := a.db.QueryRowContext(ctx, `SELECT from_me, deleted, timestamp_ms, quote, media, everyone FROM wassup_messages
		WHERE chat_jid = ? AND id = ?`, chat, id).Scan(&fromMe, &deleted, &sentMs, &quoteBlob, &mediaBlob, &everyone)
	if err != nil {
		return nil, err
	}
	switch {
	case !fromMe:
		return nil, errors.New("only your own messages can be edited")
	case deleted:
		return nil, errors.New("the message was deleted")
	case mediaBlob != nil:
		return nil, errors.New("only text messages can be edited")
	case time.Since(time.UnixMilli(sentMs)) > whatsmeow.EditWindow:
		return nil, errors.New("the message can no longer be edited")
	}
	chatJID, err := types.ParseJID(chat)
	if err != nil {
		return nil, err
	}
	// A reply keeps its quote.
	var reply *waE2E.ContextInfo
	if quoteBlob != nil {
		var quote ipc.Quote
		if err := proto.Unmarshal(quoteBlob, &quote); err != nil {
			return nil, err
		}
		if reply, err = a.replyContext(ctx, chat, quote.GetMessageId()); err != nil {
			return nil, err
		}
	}
	content := &waE2E.Message{Conversation: proto.String(text)}
	if everyone != "" {
		mentioned = append(mentioned, everyoneID) // Still mentioned if the new text says so.
	}
	if reply = mentionContext(reply, text, mentioned); reply != nil {
		content = &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String(text), ContextInfo: reply}}
	}
	if !a.client.IsLoggedIn() {
		return nil, errors.New("account is not connected")
	}
	if _, err := a.client.SendMessage(ctx, chatJID, a.client.BuildEdit(chatJID, id, content)); err != nil {
		return nil, err
	}
	if err := a.setEdited(ctx, chat, id, text, everyoneIn(content, text)); err != nil {
		return nil, err
	}
	return a.message(ctx, chat, id)
}
