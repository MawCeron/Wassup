package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/MawCeron/Wassup/daemon/ipc"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
	"google.golang.org/protobuf/proto"
	"unicode"
)

// Our tables live next to whatsmeow's in the account database. Each
// migration runs once, in order; PRAGMA user_version counts those applied.
var migrations = []string{`
CREATE TABLE IF NOT EXISTS wassup_chats (
	jid                TEXT PRIMARY KEY,
	name               TEXT NOT NULL DEFAULT '',
	is_group           INTEGER NOT NULL,
	unread_count       INTEGER NOT NULL DEFAULT 0,
	last_message_at_ms INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS wassup_messages (
	chat_jid     TEXT NOT NULL REFERENCES wassup_chats(jid),
	id           TEXT NOT NULL,
	sender_jid   TEXT NOT NULL,
	from_me      INTEGER NOT NULL,
	timestamp_ms INTEGER NOT NULL,
	text         TEXT NOT NULL,
	PRIMARY KEY (chat_jid, id)
);
CREATE INDEX IF NOT EXISTS wassup_messages_by_time ON wassup_messages (chat_jid, timestamp_ms, id);
`, `
ALTER TABLE wassup_messages ADD COLUMN status INTEGER NOT NULL DEFAULT 0;
UPDATE wassup_messages SET status = 1 WHERE from_me = 1;
`, `
-- Serialized waE2E.Message holding just what is needed to download it.
ALTER TABLE wassup_messages ADD COLUMN media BLOB;
`, `
-- Profile or group picture: the server's id for it, and when it was last
-- checked, so it is not asked for again on every start.
ALTER TABLE wassup_chats ADD COLUMN avatar_id TEXT NOT NULL DEFAULT '';
ALTER TABLE wassup_chats ADD COLUMN avatar_checked_ms INTEGER NOT NULL DEFAULT 0;
`, `
-- Favorite stickers synced from the phone. action is the serialized
-- StickerAction; file_sha256 is filled once the sticker is downloaded,
-- since the sync does not carry it and sending needs it.
CREATE TABLE wassup_favorite_stickers (
	id          TEXT PRIMARY KEY,
	action      BLOB NOT NULL,
	file_sha256 BLOB,
	added_ms    INTEGER NOT NULL
);
CREATE TABLE wassup_meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
`, `
-- Favorites whose file is no longer on WhatsApp's servers; not retried.
ALTER TABLE wassup_favorite_stickers ADD COLUMN gone INTEGER NOT NULL DEFAULT 0;
`, `
-- Serialized ipc.Quote of a reply, without the quoted sender's name.
ALTER TABLE wassup_messages ADD COLUMN quote BLOB;
`, `
-- Disappearing messages: each chat's timer, and when each message goes.
ALTER TABLE wassup_chats ADD COLUMN disappearing_seconds INTEGER NOT NULL DEFAULT 0;
ALTER TABLE wassup_messages ADD COLUMN expires_at_ms INTEGER NOT NULL DEFAULT 0;
CREATE INDEX wassup_messages_by_expiry ON wassup_messages (expires_at_ms) WHERE expires_at_ms > 0;
`, `
-- Chats locked on the phone, by any of their ids.
CREATE TABLE wassup_locked_chats (jid TEXT PRIMARY KEY);
`, `
-- Link previews, as the waE2E.ExtendedTextMessage fields that make them.
ALTER TABLE wassup_messages ADD COLUMN link BLOB;
`, `
-- Emoji reactions: one per person and message.
CREATE TABLE wassup_reactions (
	chat_jid TEXT NOT NULL,
	message_id TEXT NOT NULL,
	sender_jid TEXT NOT NULL,
	emoji TEXT NOT NULL,
	PRIMARY KEY (chat_jid, message_id, sender_jid)
);
`, `
-- Messages their sender edited, or deleted for everyone.
ALTER TABLE wassup_messages ADD COLUMN edited INTEGER NOT NULL DEFAULT 0;
ALTER TABLE wassup_messages ADD COLUMN deleted INTEGER NOT NULL DEFAULT 0;
`, `
-- How many times a message was forwarded, as its sender's phone counts.
ALTER TABLE wassup_messages ADD COLUMN forwarding_score INTEGER NOT NULL DEFAULT 0;
`, `
-- What a business offers under its message, as a serialized ipc.Message with only them.
ALTER TABLE wassup_messages ADD COLUMN options BLOB;
`, `
-- The options each person chose in a poll, as their hashes one after another;
-- none when they took their vote back.
CREATE TABLE wassup_poll_votes (
	chat_jid TEXT NOT NULL,
	message_id TEXT NOT NULL,
	sender_jid TEXT NOT NULL,
	options BLOB NOT NULL,
	timestamp_ms INTEGER NOT NULL,
	PRIMARY KEY (chat_jid, message_id, sender_jid)
);
`, `
-- The word that mentions the whole group in a message, without its "@".
ALTER TABLE wassup_messages ADD COLUMN everyone TEXT NOT NULL DEFAULT '';
-- Groups whose mentions of everyone are muted on the phone; -1 is forever.
CREATE TABLE wassup_muted_everyone (
	jid      TEXT PRIMARY KEY,
	until_ms INTEGER NOT NULL
);
`}

func migrate(ctx context.Context, db *sql.DB) error {
	var version int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	for ; version < len(migrations); version++ {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, migrations[version])
		if err == nil {
			_, err = tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, version+1))
		}
		if err == nil {
			err = tx.Commit()
		}
		if err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", version+1, err)
		}
	}
	return nil
}

const (
	defaultPageSize = 50
	maxPageSize     = 500
	// Most messages loaded to reach a search result, and most results.
	maxFromCount   = 2000
	maxSearchCount = 50
)

// messageText returns a message's text, a bracketed placeholder for content
// that is not shown yet, or "" for messages that are not shown at all.
func messageText(evt *events.Message) string {
	if evt.IsEdit {
		return "" // TODO: apply edits to the stored message instead of skipping them.
	}
	m := evt.Message
	switch {
	case m.GetConversation() != "":
		return m.GetConversation()
	case m.GetExtendedTextMessage() != nil:
		return m.GetExtendedTextMessage().GetText()
	case m.GetStickerMessage() != nil:
		return "" // Carried as media.
	case m.GetImageMessage() != nil:
		return m.GetImageMessage().GetCaption() // The image is carried as media.
	case m.GetVideoMessage() != nil:
		return m.GetVideoMessage().GetCaption() // The video is carried as media.
	case m.GetAudioMessage() != nil:
		return "" // Carried as media.
	case m.GetDocumentMessage() != nil:
		return m.GetDocumentMessage().GetCaption() // The file is carried as media.
	case sharedOf(m) != nil:
		return sharedText(m) // The rest is carried as media.
	}
	// Reactions, receipts and protocol messages are not chat messages.
	return ""
}

// saveMessage stores a text message and updates its chat. It returns nil
// for messages that are not text or were already stored.
func (a *account) saveMessage(ctx context.Context, evt *events.Message) (*ipc.Message, *ipc.Chat, error) {
	return a.storeMessage(ctx, evt, true)
}

// storeMessage keeps a message. A live one counts as unread unless it is
// the user's own, which means the chat was read; one from the history
// leaves the unread count alone.
func (a *account) storeMessage(ctx context.Context, evt *events.Message, live bool) (*ipc.Message, *ipc.Chat, error) {
	info := evt.Info
	if evt.IsEdit || info.Chat == types.StatusBroadcastJID {
		return nil, nil, nil
	}
	original := evt.Message
	content, options := ordinary(original)
	if content != original {
		evt = &events.Message{Info: info, Message: content}
	}
	text := messageText(evt)
	media := mediaOf(content)
	if text == "" && media == nil {
		if kinds := unknownKinds(original); live && len(kinds) > 0 {
			a.log.Warn("message not shown", "id", info.ID, "kinds", kinds)
		}
		return nil, nil, nil
	}
	var optionsBlob []byte
	if len(options) > 0 {
		var err error
		if optionsBlob, err = proto.Marshal(&ipc.Message{Options: options}); err != nil {
			return nil, nil, err
		}
	}
	quote := quoteOf(evt.Message)
	var quoteBlob []byte
	if quote != nil {
		var err error
		if quoteBlob, err = proto.Marshal(quote); err != nil {
			return nil, nil, err
		}
		a.nameQuote(ctx, quote)
	}
	var linkBlob []byte
	if link := linkOf(evt.Message); link != nil {
		var err error
		if linkBlob, err = proto.Marshal(link); err != nil {
			return nil, nil, err
		}
	}
	var mediaBlob []byte
	if media != nil {
		var err error
		if mediaBlob, err = proto.Marshal(media); err != nil {
			return nil, nil, err
		}
	}
	msg := &ipc.Message{
		AccountId:   a.id,
		ChatJid:     info.Chat.String(),
		Id:          info.ID,
		SenderJid:   info.Sender.ToNonAD().String(),
		FromMe:      info.IsFromMe,
		TimestampMs: info.Timestamp.UnixMilli(),
		Text:        text,
		Media:       a.ipcMedia(mediaBlob),
		Quote:       quote,
		Link:        a.ipcLink(linkBlob),
		Options:     shownOptions(optionsBlob),

		ForwardingScore: forwardingScoreOf(evt.Message),
	}
	if shared := sharedOf(content); shared != nil {
		a.showShared(ctx, msg, shared)
	}
	everyone := everyoneIn(evt.Message, text)
	msg.Mentions = withEveryone(a.mentionsIn(ctx, text, map[string]string{}), everyone)
	if quote != nil {
		// After the blob is made: the database keeps the image's bytes.
		a.showQuoteThumbnail(quote)
	}
	if msg.FromMe {
		msg.Status = ipc.MessageStatus_MESSAGE_STATUS_SENT
	} else {
		msg.SenderName = a.contactName(ctx, info.Sender.ToNonAD())
		if msg.SenderName == "" {
			msg.SenderName = ownName(info)
		}
	}

	// Resolved before the transaction: it may ask the server for a group name.
	var known bool
	var storedName string
	err := a.db.QueryRowContext(ctx, `SELECT 1, name FROM wassup_chats WHERE jid = ?`, msg.ChatJid).Scan(&known, &storedName)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, err
	}
	name, timer := "", uint32(0)
	// A channel stored before its name was looked up gets it now.
	if !known || (isChannel(info.Chat) && storedName == "") {
		name, timer = a.chatName(ctx, evt)
	}
	expiration := expirationOf(evt.Message)
	var expiresAt int64
	if expiration > 0 {
		expiresAt = msg.TimestampMs + int64(expiration)*1000
		timer = expiration // The latest message tells the chat's timer best.
	}

	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO wassup_chats (jid, name, is_group, disappearing_seconds)
		VALUES (?, ?, ?, ?)`, msg.ChatJid, name, info.IsGroup, timer)
	if err != nil {
		return nil, nil, err
	}
	if known && name != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE wassup_chats SET name = ? WHERE jid = ? AND name = ''`,
			name, msg.ChatJid); err != nil {
			return nil, nil, err
		}
	}
	if expiration > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE wassup_chats SET disappearing_seconds = ? WHERE jid = ?`,
			expiration, msg.ChatJid); err != nil {
			return nil, nil, err
		}
	}

	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO wassup_messages
		(chat_jid, id, sender_jid, from_me, timestamp_ms, text, status, media, quote, expires_at_ms, link, forwarding_score, options, everyone)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		msg.ChatJid, msg.Id, msg.SenderJid, msg.FromMe, msg.TimestampMs, text, msg.Status, mediaBlob, quoteBlob, expiresAt, linkBlob, msg.ForwardingScore, optionsBlob, everyone)
	if err != nil {
		return nil, nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, nil, nil // Redelivered.
	}

	// Replying from any device means the chat was read.
	_, err = tx.ExecContext(ctx, `UPDATE wassup_chats SET
		last_message_at_ms = max(last_message_at_ms, ?),
		unread_count = CASE WHEN NOT ? THEN unread_count WHEN ? THEN 0 ELSE unread_count + 1 END
		WHERE jid = ?`, msg.TimestampMs, live, msg.FromMe, msg.ChatJid)
	if err != nil {
		return nil, nil, err
	}
	chat, err := a.scanChat(ctx, tx.QueryRowContext(ctx, chatQuery+` WHERE jid = ?`, msg.ChatJid))
	if err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	return msg, a.named(ctx, chat), nil
}

// isChannel reports whether a chat is a WhatsApp channel.
func isChannel(jid types.JID) bool {
	return jid.Server == types.NewsletterServer
}

// channelName asks the server for a channel's name.
func (a *account) channelName(ctx context.Context, jid types.JID) (string, error) {
	channel, err := a.client.GetNewsletterInfo(ctx, jid)
	if err != nil {
		return "", err
	}
	return channel.ThreadMeta.Name.Text, nil
}

// chatName looks up a display name for a chat seen for the first time.
// For groups it also returns their disappearing timer.
func (a *account) chatName(ctx context.Context, evt *events.Message) (string, uint32) {
	if isChannel(evt.Info.Chat) {
		name, err := a.channelName(ctx, evt.Info.Chat)
		if err != nil {
			a.log.Warn("channel info", "chat", evt.Info.Chat, "err", err)
		}
		return name, 0
	}
	if evt.Info.IsGroup {
		group, err := a.client.GetGroupInfo(ctx, evt.Info.Chat)
		if err != nil {
			a.log.Warn("group info", "chat", evt.Info.Chat, "err", err)
			return "", 0
		}
		var timer uint32
		if group.IsEphemeral {
			timer = group.DisappearingTimer
		}
		return group.Name, timer
	}
	if name := a.contactName(ctx, evt.Info.Chat); name != "" {
		return name, 0
	}
	if !evt.Info.IsFromMe {
		return ownName(evt.Info), 0
	}
	// Someone the user wrote to first: their number, which a hidden id lacks.
	if phone := a.phoneOf(ctx, evt.Info.Chat); evt.Info.Chat.Server == types.HiddenUserServer && phone != "" {
		return "+" + phone, 0
	}
	return "", 0
}

// contactName returns the best known name for a user: the address book
// name first, then the name they chose. Hidden (LID) users are looked up
// by their phone number too, since address book names are stored there.
func (a *account) contactName(ctx context.Context, user types.JID) string {
	store := a.client.Store
	if store.Contacts == nil { // Nil until the device is linked.
		return ""
	}
	candidates := []types.JID{user}
	if user.Server == types.HiddenUserServer && store.LIDs != nil {
		if pn, err := store.LIDs.GetPNForLID(ctx, user); err == nil && !pn.IsEmpty() {
			candidates = []types.JID{pn, user}
		}
	}
	var contacts []types.ContactInfo
	for _, jid := range candidates {
		if c, err := store.Contacts.GetContact(ctx, jid); err == nil && c.Found {
			contacts = append(contacts, c)
		}
	}
	for _, c := range contacts {
		for _, name := range []string{c.FullName, c.FirstName, c.BusinessName} {
			if name != "" {
				return name
			}
		}
	}
	for _, c := range contacts {
		if c.PushName != "" {
			return c.PushName
		}
	}
	return ""
}

// named refreshes a one-to-one chat's name from the contacts, which may
// have learned it after the chat was stored.
func (a *account) named(ctx context.Context, chat *ipc.Chat) *ipc.Chat {
	if chat.IsGroup || chat.IsChannel {
		return chat
	}
	if jid, err := types.ParseJID(chat.Jid); err == nil {
		if name := a.contactName(ctx, jid); name != "" {
			chat.Name = name
		}
	}
	return chat
}

// lastMessageText previews a message on one line: its text, or for media
// without a caption what kind it is, as a quote shows it.
func lastMessageText(text string, media []byte) string {
	var m waE2E.Message
	if media != nil && proto.Unmarshal(media, &m) == nil {
		if shared := sharedSummary(&m); shared != "" {
			text = shared
		} else if text == "" {
			text = quotedText(&m)
		}
	}
	return strings.Join(strings.Fields(text), " ")
}

// chatQuery reads chats with their newest message, found through the
// (chat_jid, timestamp_ms, id) index.
const chatQuery = `SELECT jid, name, is_group, unread_count, last_message_at_ms, avatar_id,
	EXISTS (SELECT 1 FROM wassup_locked_chats l WHERE l.jid = wassup_chats.jid),
	m.text, m.from_me, m.sender_jid, m.status, m.media, m.deleted, m.everyone
	FROM wassup_chats LEFT JOIN wassup_messages m ON m.chat_jid = wassup_chats.jid AND m.id =
		(SELECT id FROM wassup_messages WHERE chat_jid = wassup_chats.jid ORDER BY timestamp_ms DESC, id DESC LIMIT 1)`

func (a *account) scanChat(ctx context.Context, row interface{ Scan(...any) error }) (*ipc.Chat, error) {
	c := &ipc.Chat{AccountId: a.id}
	var avatarID string
	var text, sender, everyone sql.NullString
	var fromMe sql.NullBool
	var status sql.NullInt32
	var media []byte
	var deleted sql.NullBool
	if err := row.Scan(&c.Jid, &c.Name, &c.IsGroup, &c.UnreadCount, &c.LastMessageAtMs, &avatarID, &c.Locked,
		&text, &fromMe, &sender, &status, &media, &deleted, &everyone); err != nil {
		return nil, err
	}
	if jid, err := types.ParseJID(c.Jid); err == nil {
		c.IsChannel = isChannel(jid)
	}
	if text.Valid {
		c.LastMessage = a.namedMentions(ctx, lastMessageText(text.String, media), everyone.String)
		if deleted.Bool {
			c.LastMessage = tr("This message was deleted")
		}
		c.LastFromMe, c.LastStatus = fromMe.Bool, ipc.MessageStatus(status.Int32)
		if c.IsGroup && !c.LastFromMe {
			if jid, err := types.ParseJID(sender.String); err == nil {
				c.LastSenderName = a.contactName(ctx, jid)
			}
		}
	}
	if path := a.avatarPath(c.Jid, avatarID); path != "" {
		if _, err := os.Stat(path); err == nil {
			c.AvatarPath = path
		}
	}
	return c, nil
}

func (a *account) listChats(ctx context.Context) ([]*ipc.Chat, error) {
	rows, err := a.db.QueryContext(ctx, chatQuery+` ORDER BY last_message_at_ms DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var chats []*ipc.Chat
	for rows.Next() {
		c, err := a.scanChat(ctx, rows)
		if err != nil {
			return nil, err
		}
		chats = append(chats, a.named(ctx, c))
	}
	return chats, rows.Err()
}

// listMessages returns up to limit messages, newest first, older than
// beforeID when it is set.
func (a *account) listMessages(ctx context.Context, chatJID, beforeID, fromID string, limit uint32) ([]*ipc.Message, error) {
	if limit == 0 {
		limit = defaultPageSize
	}
	limit = min(limit, maxPageSize)
	if fromID != "" {
		return a.queryMessages(ctx, chatJID, `
			SELECT id, sender_jid, from_me, timestamp_ms, text, status, media, quote, link, edited, deleted, forwarding_score, options, everyone FROM wassup_messages
			WHERE chat_jid = ?1 AND (timestamp_ms, id) >=
				(SELECT timestamp_ms, id FROM wassup_messages WHERE chat_jid = ?1 AND id = ?2)
			ORDER BY timestamp_ms DESC, id DESC LIMIT ?3`, chatJID, fromID, maxFromCount)
	}
	return a.queryMessages(ctx, chatJID, `
		SELECT id, sender_jid, from_me, timestamp_ms, text, status, media, quote, link, edited, deleted, forwarding_score, options, everyone FROM wassup_messages
		WHERE chat_jid = ?1 AND (?2 = '' OR (timestamp_ms, id) <
			(SELECT timestamp_ms, id FROM wassup_messages WHERE chat_jid = ?1 AND id = ?2))
		ORDER BY timestamp_ms DESC, id DESC LIMIT ?3`, chatJID, beforeID, limit)
}

// searchMessages finds the chat's messages whose text contains query,
// ignoring case and accents, newest first. SQLite's LIKE only ignores the
// case of ASCII letters, so the text is folded and compared here.
func (a *account) searchMessages(ctx context.Context, chatJID, query string) ([]*ipc.Message, error) {
	query = searchFold(strings.TrimSpace(query))
	if query == "" {
		return nil, nil
	}
	rows, err := a.db.QueryContext(ctx, `SELECT id, text FROM wassup_messages
		WHERE chat_jid = ? AND text != '' ORDER BY timestamp_ms DESC, id DESC`, chatJID)
	if err != nil {
		return nil, err
	}
	var ids []any
	for rows.Next() && len(ids) < maxSearchCount {
		var id, text string
		if rows.Scan(&id, &text) == nil && strings.Contains(searchFold(text), query) {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(ids) == 0 {
		return nil, err
	}
	return a.queryMessages(ctx, chatJID, `
		SELECT id, sender_jid, from_me, timestamp_ms, text, status, media, quote, link, edited, deleted, forwarding_score, options, everyone FROM wassup_messages
		WHERE chat_jid = ? AND id IN (?`+strings.Repeat(", ?", len(ids)-1)+`)
		ORDER BY timestamp_ms DESC, id DESC`, append([]any{chatJID}, ids...)...)
}

// searchFold lowercases text and drops its accents, so "noemi" finds "Noemí".
func searchFold(text string) string {
	folded, _, err := transform.String(transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn))), text)
	if err != nil {
		folded = text
	}
	return strings.ToLower(folded)
}

// queryMessages reads full messages of a chat from a query that selects
// id, sender_jid, from_me, timestamp_ms, text, status, media, quote, link, edited, deleted, forwarding_score, options and everyone.
func (a *account) queryMessages(ctx context.Context, chatJID, query string, args ...any) ([]*ipc.Message, error) {
	rows, err := a.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var msgs []*ipc.Message
	names := map[string]string{}
	mentionNames := map[string]string{}
	for rows.Next() {
		m := &ipc.Message{AccountId: a.id, ChatJid: chatJID}
		var mediaBlob, quoteBlob []byte
		var linkBlob, optionsBlob []byte
		var everyone string
		if err := rows.Scan(&m.Id, &m.SenderJid, &m.FromMe, &m.TimestampMs, &m.Text, &m.Status, &mediaBlob, &quoteBlob, &linkBlob, &m.Edited, &m.Deleted, &m.ForwardingScore, &optionsBlob, &everyone); err != nil {
			return nil, err
		}
		m.Media = a.ipcMedia(mediaBlob)
		m.Link = a.ipcLink(linkBlob)
		m.Options = shownOptions(optionsBlob)
		if m.Media == nil && mediaBlob != nil {
			var shared waE2E.Message
			if proto.Unmarshal(mediaBlob, &shared) == nil {
				a.showShared(ctx, m, &shared)
			}
		}
		m.Quote = a.quoteFromBlob(ctx, quoteBlob)
		m.Mentions = withEveryone(a.mentionsIn(ctx, m.Text, mentionNames), everyone)
		if !m.FromMe {
			name, ok := names[m.SenderJid]
			if !ok {
				if jid, err := types.ParseJID(m.SenderJid); err == nil {
					name = a.contactName(ctx, jid)
				}
				names[m.SenderJid] = name
			}
			m.SenderName = name
		}
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ids := make([]string, len(msgs))
	for i, m := range msgs {
		ids[i] = m.Id
	}
	reactions, err := a.reactions(ctx, chatJID, ids)
	for _, m := range msgs {
		m.Reactions = reactions[m.Id]
	}
	return msgs, err
}

// sendText sends a text message and stores it like a received one.
func (a *account) sendText(ctx context.Context, chat, text, replyTo string, mentioned []string) (*ipc.Message, *ipc.Chat, error) {
	if text == "" {
		return nil, nil, errors.New("empty message")
	}
	var reply *waE2E.ContextInfo
	if replyTo != "" {
		var err error
		if reply, err = a.replyContext(ctx, chat, replyTo); err != nil {
			return nil, nil, err
		}
	}
	content := &waE2E.Message{Conversation: proto.String(text)}
	if a.linkPreviews.Load() {
		content = withLinkPreview(ctx, text)
	}
	if reply = mentionContext(reply, text, mentioned); reply != nil {
		// Replies and mentions need the extended form, which carries their context.
		if content.ExtendedTextMessage == nil {
			content = &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String(text)}}
		}
		content.ExtendedTextMessage.ContextInfo = reply
	}
	return a.send(ctx, chat, content)
}

// replyContext quotes a stored message of the chat: its text, or its media
// with the caption, and who sent it, as WhatsApp shows a reply.
func (a *account) replyContext(ctx context.Context, chat, id string) (*waE2E.ContextInfo, error) {
	var sender, text string
	var fromMe bool
	var mediaBlob []byte
	err := a.db.QueryRowContext(ctx, `SELECT sender_jid, from_me, text, media FROM wassup_messages
		WHERE chat_jid = ? AND id = ?`, chat, id).Scan(&sender, &fromMe, &text, &mediaBlob)
	if err != nil {
		return nil, fmt.Errorf("message to reply to: %w", err)
	}
	if fromMe && a.client.Store.ID != nil {
		sender = a.client.Store.ID.ToNonAD().String()
	}
	quoted := &waE2E.Message{Conversation: proto.String(text)}
	if mediaBlob != nil {
		quoted = &waE2E.Message{}
		if err := proto.Unmarshal(mediaBlob, quoted); err != nil {
			return nil, err
		}
	}
	return &waE2E.ContextInfo{StanzaID: proto.String(id), Participant: proto.String(sender), QuotedMessage: quoted}, nil
}

// send delivers content to a chat and stores it like a received message.
func (a *account) send(ctx context.Context, chat string, content *waE2E.Message) (*ipc.Message, *ipc.Chat, error) {
	if !a.client.IsLoggedIn() {
		return nil, nil, errors.New("account is not connected")
	}
	to, err := types.ParseJID(chat)
	if err != nil {
		return nil, nil, err
	}
	// Own messages follow the chat's timer, as the other members expect.
	if timer := a.disappearing(ctx, chat); timer > 0 {
		content = withExpiration(content, timer)
	}
	resp, err := a.client.SendMessage(ctx, to, onWire(content))
	if err != nil {
		return nil, nil, err
	}
	// The server may route the message to the contact's other identity (LID or phone number).
	if !resp.Chat.IsEmpty() {
		to = resp.Chat
	}
	sender := resp.Sender
	if sender.IsEmpty() {
		sender = *a.client.Store.ID
	}
	return a.saveMessage(ctx, &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: to, Sender: sender, IsFromMe: true, IsGroup: to.Server == types.GroupServer},
			ID:            resp.ID,
			Timestamp:     resp.Timestamp,
		},
		Message: content,
	})
}

// onWire is a message as WhatsApp sends it: a sticker with sound goes inside
// another message, so an app that does not know them can tell.
func onWire(m *waE2E.Message) *waE2E.Message {
	if soundOf(m) == nil {
		return m
	}
	return &waE2E.Message{AudioStickerMessage: &waE2E.FutureProofMessage{Message: m}}
}

// markRead clears a chat's unread count and, when connected, tells the
// senders their messages were read.
func (a *account) markRead(ctx context.Context, chatJID string) (*ipc.Chat, error) {
	chat, err := types.ParseJID(chatJID)
	if err != nil {
		return nil, err
	}
	rows, err := a.db.QueryContext(ctx, `
		SELECT id, sender_jid FROM wassup_messages WHERE chat_jid = ? AND from_me = 0
		ORDER BY timestamp_ms DESC LIMIT (SELECT unread_count FROM wassup_chats WHERE jid = ?)`,
		chatJID, chatJID)
	if err != nil {
		return nil, err
	}
	bySender := map[string][]types.MessageID{}
	for rows.Next() {
		var id, sender string
		if err := rows.Scan(&id, &sender); err != nil {
			rows.Close()
			return nil, err
		}
		bySender[sender] = append(bySender[sender], id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if a.client.IsLoggedIn() {
		// Receipts are best effort: the chat is read here even if they fail.
		for sender, ids := range bySender {
			from, err := types.ParseJID(sender)
			if err == nil {
				err = a.client.MarkRead(ctx, ids, time.Now(), chat, from)
			}
			if err != nil {
				a.log.Warn("read receipt", "chat", chatJID, "err", err)
			}
		}
	}

	if _, err := a.db.ExecContext(ctx, `UPDATE wassup_chats SET unread_count = 0 WHERE jid = ?`, chatJID); err != nil {
		return nil, err
	}
	c, err := a.scanChat(ctx, a.db.QueryRowContext(ctx, chatQuery+` WHERE jid = ?`, chatJID))
	if err != nil {
		return nil, err
	}
	return a.named(ctx, c), nil
}

// receiptStatus maps a receipt from a contact to the status it proves, or
// unspecified for receipts that say nothing about own messages.
func receiptStatus(t types.ReceiptType) ipc.MessageStatus {
	switch t {
	case types.ReceiptTypeDelivered:
		return ipc.MessageStatus_MESSAGE_STATUS_DELIVERED
	case types.ReceiptTypeRead, types.ReceiptTypePlayed:
		return ipc.MessageStatus_MESSAGE_STATUS_READ
	}
	return ipc.MessageStatus_MESSAGE_STATUS_UNSPECIFIED
}

// advanceStatus moves own messages forward to status and returns the ids
// that changed, by chat. Statuses never go back.
func (a *account) advanceStatus(ctx context.Context, ids []types.MessageID, status ipc.MessageStatus) (map[string][]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := []any{status, status}
	for _, id := range ids {
		args = append(args, id)
	}
	// Message ids are random and unique enough to match without the chat,
	// whose id may differ between phone-number and hidden (LID) forms.
	rows, err := a.db.QueryContext(ctx, `UPDATE wassup_messages SET status = ?
		WHERE from_me = 1 AND status < ? AND id IN (?`+strings.Repeat(", ?", len(ids)-1)+`)
		RETURNING chat_jid, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	changed := map[string][]string{}
	for rows.Next() {
		var chat, id string
		if err := rows.Scan(&chat, &id); err != nil {
			return nil, err
		}
		changed[chat] = append(changed[chat], id)
	}
	return changed, rows.Err()
}
