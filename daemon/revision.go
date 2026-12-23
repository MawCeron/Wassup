package main

import (
	"context"
	"database/sql"
	"errors"
	"os"

	"github.com/MawCeron/Wassup/daemon/ipc"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// revision applies an edit or a deletion for everyone to the message it
// targets. It reports whether e was one of them, and returns the message as
// it is now, or nil when it was not stored or the sender may not change it.
func (a *account) revision(ctx context.Context, e *events.Message) (*ipc.Message, bool, error) {
	var kind waE2E.ProtocolMessage_Type
	var id string
	var edited *waE2E.Message
	if secret := e.Message.GetSecretEncryptedMessage(); secret != nil {
		// An edit in the newer form: its content is encrypted with the secret
		// of the message it edits.
		if secret.GetSecretEncType() != waE2E.SecretEncryptedMessage_MESSAGE_EDIT {
			return nil, false, nil
		}
		content, err := a.client.DecryptSecretEncryptedMessage(ctx, e)
		if err != nil {
			return nil, true, err
		}
		if inner := content.GetProtocolMessage(); inner != nil && inner.GetType() == waE2E.ProtocolMessage_MESSAGE_EDIT {
			content = inner.GetEditedMessage()
		}
		kind, id, edited = waE2E.ProtocolMessage_MESSAGE_EDIT, secret.GetTargetMessageKey().GetID(), content
	} else if pm := e.Message.GetProtocolMessage(); pm != nil && pm.Type != nil { // The zero value of the type is REVOKE.
		kind, id, edited = pm.GetType(), pm.GetKey().GetID(), pm.GetEditedMessage()
		if kind != waE2E.ProtocolMessage_REVOKE && kind != waE2E.ProtocolMessage_MESSAGE_EDIT {
			return nil, false, nil
		}
	} else {
		return nil, false, nil
	}
	chat := e.Info.Chat.String()
	var sender string
	var fromMe bool
	err := a.db.QueryRowContext(ctx, `SELECT sender_jid, from_me FROM wassup_messages WHERE chat_jid = ? AND id = ?`,
		chat, id).Scan(&sender, &fromMe)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, true, nil // Not here: older than the history, or never received.
	} else if err != nil {
		return nil, true, err
	}
	if !a.mayRevise(ctx, e, sender, fromMe, kind) {
		a.log.Warn("change of a message by someone else", "chat", chat, "id", id)
		return nil, true, nil
	}
	if kind == waE2E.ProtocolMessage_REVOKE {
		err = a.markDeleted(ctx, chat, id)
	} else {
		edited, _ = ordinary(edited)
		text := messageText(&events.Message{Message: edited})
		if text == "" {
			return nil, true, nil
		}
		err = a.setEdited(ctx, chat, id, text, everyoneIn(edited, text))
	}
	if err != nil {
		return nil, true, err
	}
	msg, err := a.message(ctx, chat, id)
	return msg, true, err
}

// markDeleted records that a message was deleted for everyone: its content
// goes, and so do the files it left in the cache.
func (a *account) markDeleted(ctx context.Context, chat, id string) error {
	files := a.filesOnlyOf(ctx, chat, id)
	_, err := a.db.ExecContext(ctx, `UPDATE wassup_messages
		SET text = '', media = NULL, quote = NULL, link = NULL, options = NULL, deleted = 1
		WHERE chat_jid = ? AND id = ?`, chat, id)
	if err == nil {
		a.removeFiles(files)
		err = a.removeVotes(ctx, chat, id)
	}
	return err
}

func (a *account) removeFiles(files []string) {
	for _, f := range files {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			a.log.Warn("delete cached file", "err", err)
		}
	}
}

// setEdited gives a message its new text, with the word in it that mentions
// everyone, if any, and marks it as edited. The old link
// preview belongs to the old text.
func (a *account) setEdited(ctx context.Context, chat, id, text, everyone string) error {
	_, err := a.db.ExecContext(ctx, `UPDATE wassup_messages SET text = ?, everyone = ?, link = NULL, edited = 1
		WHERE chat_jid = ? AND id = ? AND NOT deleted`, text, everyone, chat, id)
	return err
}

// message reads one stored message, or nil when there is none.
func (a *account) message(ctx context.Context, chat, id string) (*ipc.Message, error) {
	msgs, err := a.queryMessages(ctx, chat, `
		SELECT id, sender_jid, from_me, timestamp_ms, text, status, media, quote, link, edited, deleted, forwarding_score, options, everyone FROM wassup_messages
		WHERE chat_jid = ? AND id = ?`, chat, id)
	if err != nil || len(msgs) == 0 {
		return nil, err
	}
	return msgs[0], nil
}

// mayRevise reports whether the sender of e may edit or delete the message
// stored as written by sender: its own author, or for a deletion, a group
// admin, which the server marks.
func (a *account) mayRevise(ctx context.Context, e *events.Message, sender string, fromMe bool, kind waE2E.ProtocolMessage_Type) bool {
	if kind == waE2E.ProtocolMessage_REVOKE && e.Info.Edit == types.EditAttributeAdminRevoke {
		return true
	}
	if fromMe || e.Info.IsFromMe {
		return fromMe && e.Info.IsFromMe
	}
	jid, err := types.ParseJID(sender)
	return err == nil && a.sameUser(ctx, jid, e.Info.Sender)
}

// sameUser reports whether two ids are one person, who can appear by phone
// number or by hidden (LID) id.
func (a *account) sameUser(ctx context.Context, x, y types.JID) bool {
	return a.byPhone(ctx, x) == a.byPhone(ctx, y)
}

// byPhone is a person's id by phone number when it is known, and otherwise
// the one given, without the device.
func (a *account) byPhone(ctx context.Context, j types.JID) types.JID {
	j = j.ToNonAD()
	if j.Server == types.HiddenUserServer && a.client.Store.LIDs != nil {
		if pn, err := a.client.Store.LIDs.GetPNForLID(ctx, j); err == nil && !pn.IsEmpty() {
			return pn.ToNonAD()
		}
	}
	return j
}

// filesOnlyOf lists the cached files that belong to this message alone. Files
// are named after their content, so a media file that another stored message
// has too is kept.
func (a *account) filesOnlyOf(ctx context.Context, chat, id string) []string {
	var media, link, quote []byte
	err := a.db.QueryRowContext(ctx, `SELECT media, link, quote FROM wassup_messages WHERE chat_jid = ? AND id = ?`,
		chat, id).Scan(&media, &link, &quote)
	if err != nil {
		return nil
	}
	return a.unsharedFiles(ctx, chat, id, media, link, quote)
}

// unsharedFiles lists the cached files of the message chat and id, with the
// given blobs, that no other stored message uses. Media is kept while another
// message has the same file, and the message itself does not count.
func (a *account) unsharedFiles(ctx context.Context, chat, id string, media, link, quote []byte) []string {
	var m waE2E.Message
	if media != nil && proto.Unmarshal(media, &m) == nil {
		file, _ := downloadable(&m)
		var shared bool
		err := a.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM wassup_messages
			WHERE media IS NOT NULL AND instr(media, ?) > 0 AND NOT (chat_jid = ? AND id = ?))`,
			file.GetFileSHA256(), chat, id).Scan(&shared)
		if err != nil || shared {
			media = nil
		}
	}
	return a.cachedFiles(media, link, quote)
}
