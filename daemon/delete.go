package main

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/MawCeron/Wassup/daemon/ipc"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// deleteMessageForMeVersion is the version WhatsApp gives that mutation.
const deleteMessageForMeVersion = 3

// deleteForEveryone takes back one of the user's own messages: the others
// see it deleted, and so does the chat here.
func (a *account) deleteForEveryone(ctx context.Context, chat, id string) (*ipc.Message, error) {
	var fromMe, deleted bool
	err := a.db.QueryRowContext(ctx, `SELECT from_me, deleted FROM wassup_messages WHERE chat_jid = ? AND id = ?`,
		chat, id).Scan(&fromMe, &deleted)
	if err != nil {
		return nil, err
	}
	switch {
	case !fromMe:
		return nil, errors.New("only your own messages can be deleted for everyone")
	case deleted:
		return nil, errors.New("the message was already deleted")
	}
	chatJID, err := types.ParseJID(chat)
	if err != nil {
		return nil, err
	}
	if !a.client.IsLoggedIn() {
		return nil, errors.New("account is not connected")
	}
	if _, err := a.client.SendMessage(ctx, chatJID, a.client.BuildRevoke(chatJID, types.EmptyJID, id)); err != nil {
		return nil, err
	}
	if err := a.markDeleted(ctx, chat, id); err != nil {
		return nil, err
	}
	return a.message(ctx, chat, id)
}

// deleteForMe removes a message from this account, and from the phone.
func (a *account) deleteForMe(ctx context.Context, chat, id string) error {
	var fromMe bool
	var sender string
	var sentMs int64
	err := a.db.QueryRowContext(ctx, `SELECT from_me, sender_jid, timestamp_ms FROM wassup_messages
		WHERE chat_jid = ? AND id = ?`, chat, id).Scan(&fromMe, &sender, &sentMs)
	if err != nil {
		return err
	}
	if _, err := a.removeMessage(ctx, chat, id); err != nil {
		return err
	}
	chatJID, err := types.ParseJID(chat)
	if err != nil || !a.client.IsLoggedIn() {
		return nil // Gone here; the phone keeps it until it is told.
	}
	// Whoever wrote it is named only in groups, and not when it is the user.
	author, mine := "0", "0"
	if fromMe {
		mine = "1"
	} else if chatJID.Server == types.GroupServer {
		author = sender
	}
	err = a.client.SendAppState(ctx, appstate.PatchInfo{
		Type: appstate.WAPatchRegularHigh,
		Mutations: []appstate.MutationInfo{{
			Index:   []string{appstate.IndexDeleteMessageForMe, chat, id, mine, author},
			Version: deleteMessageForMeVersion,
			Value: &waSyncAction.SyncActionValue{
				Timestamp: proto.Int64(time.Now().UnixMilli()),
				DeleteMessageForMeAction: &waSyncAction.DeleteMessageForMeAction{
					DeleteMedia:      proto.Bool(false),
					MessageTimestamp: proto.Int64(sentMs / 1000),
				},
			},
		}},
	})
	if err != nil {
		a.log.Warn("tell the phone about a deleted message", "err", err)
	}
	return nil
}

// unreadAmong counts how many of ids are unread in chat. Unread messages are
// the newest ones from others, as many as the chat's unread count, the same
// window markRead uses. It must run before the messages go, since removing
// them moves that window.
func (a *account) unreadAmong(ctx context.Context, chat string, ids []string) (int, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT id FROM wassup_messages WHERE chat_jid = ? AND from_me = 0
		ORDER BY timestamp_ms DESC LIMIT (SELECT unread_count FROM wassup_chats WHERE jid = ?)`, chat, chat)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	window := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return 0, err
		}
		window[id] = true
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		if window[id] {
			n++
		}
	}
	return n, nil
}

// dropUnread takes n messages that were unread out of a chat's unread count,
// once they are gone. n comes from unreadAmong.
func (a *account) dropUnread(ctx context.Context, chat string, n int) error {
	if n == 0 {
		return nil
	}
	_, err := a.db.ExecContext(ctx, `UPDATE wassup_chats SET unread_count = max(unread_count - ?, 0) WHERE jid = ?`, n, chat)
	return err
}

// removeMessage drops a message, its reactions, its votes and the files only it used.
// It says whether the message was there.
func (a *account) removeMessage(ctx context.Context, chat, id string) (bool, error) {
	var one int
	err := a.db.QueryRowContext(ctx, `SELECT 1 FROM wassup_messages WHERE chat_jid = ? AND id = ?`, chat, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	unread, err := a.unreadAmong(ctx, chat, []string{id})
	if err != nil {
		return false, err
	}
	files := a.filesOnlyOf(ctx, chat, id)
	if _, err := a.db.ExecContext(ctx, `DELETE FROM wassup_messages WHERE chat_jid = ? AND id = ?`, chat, id); err != nil {
		return false, err
	}
	if err := a.dropUnread(ctx, chat, unread); err != nil {
		return true, err
	}
	if _, err := a.db.ExecContext(ctx, `DELETE FROM wassup_reactions WHERE chat_jid = ? AND message_id = ?`, chat, id); err != nil {
		return true, err
	}
	if err := a.removeVotes(ctx, chat, id); err != nil {
		return true, err
	}
	a.removeFiles(files)
	return true, nil
}
