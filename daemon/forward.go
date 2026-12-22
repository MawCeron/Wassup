package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"

	"github.com/MawCeron/Wassup/daemon/ipc"
)

// forwardingScoreOf is how many times a message was forwarded before, as its
// sender's phone counted, or 0.
func forwardingScoreOf(m *waE2E.Message) uint32 {
	for _, c := range contextsOf(m) {
		if c.GetIsForwarded() || c.GetForwardingScore() > 0 {
			return max(c.GetForwardingScore(), 1)
		}
	}
	return 0
}

// forwardContext is the context of a forwarded message: it carries none of
// the original's replies, mentions or timer.
func forwardContext(score uint32) *waE2E.ContextInfo {
	return &waE2E.ContextInfo{IsForwarded: proto.Bool(true), ForwardingScore: proto.Uint32(score + 1)}
}

// forwardContent builds what is sent to forward a stored message: the same
// text or file, which is already on WhatsApp's servers, marked as forwarded.
func forwardContent(text string, media, link []byte, score uint32) (*waE2E.Message, error) {
	ctx := forwardContext(score)
	if media == nil {
		t := &waE2E.ExtendedTextMessage{Text: proto.String(text), ContextInfo: ctx}
		if link != nil {
			var preview waE2E.ExtendedTextMessage
			if err := proto.Unmarshal(link, &preview); err != nil {
				return nil, err
			}
			t.MatchedText, t.Title = preview.MatchedText, preview.Title
			t.Description, t.JPEGThumbnail = preview.Description, preview.JPEGThumbnail
		}
		return &waE2E.Message{ExtendedTextMessage: t}, nil
	}
	var m waE2E.Message
	if err := proto.Unmarshal(media, &m); err != nil {
		return nil, err
	}
	switch {
	case m.ImageMessage != nil:
		m.ImageMessage.ContextInfo, m.ImageMessage.ViewOnce = ctx, nil
	case m.VideoMessage != nil:
		m.VideoMessage.ContextInfo, m.VideoMessage.ViewOnce = ctx, nil
	case m.AudioMessage != nil:
		m.AudioMessage.ContextInfo, m.AudioMessage.ViewOnce = ctx, nil
	case m.DocumentMessage != nil:
		m.DocumentMessage.ContextInfo = ctx
	case m.StickerMessage != nil:
		m.StickerMessage.ContextInfo = ctx
	case m.ContactMessage != nil:
		m.ContactMessage.ContextInfo = ctx
	case m.ContactsArrayMessage != nil:
		m.ContactsArrayMessage.ContextInfo = ctx
	case m.LocationMessage != nil:
		m.LocationMessage.ContextInfo, m.LocationMessage.IsLive = ctx, nil
	case m.PollCreationMessage != nil:
		// A new poll, without votes; a date in the past would close it already.
		p := m.PollCreationMessage
		p.ContextInfo = ctx
		if pollEnd(p) <= time.Now().UnixMilli() {
			p.EndTime = nil
		}
		secret := make([]byte, 32)
		rand.Read(secret) // Never fails.
		m.MessageContextInfo = &waE2E.MessageContextInfo{MessageSecret: secret}
	default:
		return nil, errors.New("this message cannot be forwarded")
	}
	return &m, nil
}

// forward sends a stored message to a chat as forwarded.
func (a *account) forward(ctx context.Context, chat, sourceChat, id string) (*ipc.Message, *ipc.Chat, error) {
	var text string
	var media, link []byte
	var score uint32
	var deleted bool
	err := a.db.QueryRowContext(ctx, `SELECT text, media, link, forwarding_score, deleted FROM wassup_messages
		WHERE chat_jid = ? AND id = ?`, sourceChat, id).Scan(&text, &media, &link, &score, &deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, errors.New("unknown message")
	} else if err != nil {
		return nil, nil, err
	}
	if deleted || (text == "" && media == nil) {
		return nil, nil, errors.New("this message cannot be forwarded")
	}
	content, err := forwardContent(text, media, link, score)
	if err != nil {
		return nil, nil, err
	}
	return a.send(ctx, chat, content)
}

// forwardAll forwards a message to each chat, in order, telling about every
// one that gets it. It returns an error naming how many chats it did not reach.
func (a *account) forwardAll(ctx context.Context, sourceChat, id string, chats []string, sent func(*ipc.Message, *ipc.Chat)) error {
	failed, first := 0, error(nil)
	for _, chat := range chats {
		msg, c, err := a.forward(ctx, chat, sourceChat, id)
		if err != nil {
			failed++
			if first == nil {
				first = err
			}
			continue
		}
		sent(msg, c)
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d chats did not get it: %w", failed, len(chats), first)
	}
	return nil
}
