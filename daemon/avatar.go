package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/MawCeron/Wassup/daemon/ipc"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

const (
	// avatarRecheck is how long a picture, or its absence, is trusted before
	// asking the server again. Picture change events refresh it sooner.
	avatarRecheck = 24 * time.Hour
	// Pictures are small previews; anything bigger is not one.
	avatarMaxBytes = 1 << 20
)

var avatarClient = &http.Client{Timeout: 30 * time.Second}

// avatarPath names a chat's cached picture after the chat and the picture
// id, so a new picture never shows an old file.
func (a *account) avatarPath(chatJID, id string) string {
	if a.avatarDir == "" || id == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(chatJID))
	return filepath.Join(a.avatarDir, hex.EncodeToString(sum[:8])+"-"+hex.EncodeToString([]byte(id))+".jpg")
}

// fetchAvatar checks a chat's picture in the background and tells every UI
// when a new one is cached.
func (d *daemon) fetchAvatar(a *account, chatJID string) {
	if jid, err := types.ParseJID(chatJID); err == nil && isChannel(jid) {
		d.fetchChannel(a, jid)
		return
	}
	a.inBackground("avatar/"+chatJID, func() {
		ctx := context.Background()
		changed, err := a.refreshAvatar(ctx, chatJID)
		if err != nil {
			a.log.Warn("fetch avatar", "chat", chatJID, "err", err)
			return
		}
		if !changed {
			return
		}
		chat, err := a.scanChat(ctx, a.db.QueryRowContext(ctx, chatQuery+` WHERE jid = ?`, chatJID))
		if errors.Is(err, sql.ErrNoRows) {
			d.broadcast(&ipc.Event{Kind: &ipc.Event_PersonAvatar{PersonAvatar: &ipc.PersonAvatar{
				AccountId: a.id, Jid: chatJID, AvatarPath: a.personAvatar(chatJID)}}})
			return
		}
		if err != nil {
			a.log.Warn("fetch avatar", "chat", chatJID, "err", err)
			return
		}
		d.broadcast(&ipc.Event{Kind: &ipc.Event_ChatChanged{ChatChanged: a.named(ctx, chat)}})
	})
}

// refreshAvatar asks the server for a chat's picture unless it was checked
// recently, and reports whether the cached picture changed.
func (a *account) refreshAvatar(ctx context.Context, chatJID string) (bool, error) {
	if !a.client.IsLoggedIn() {
		return false, nil
	}
	var known string
	var checked int64
	err := a.db.QueryRowContext(ctx, `SELECT avatar_id, avatar_checked_ms FROM wassup_chats WHERE jid = ?`,
		chatJID).Scan(&known, &checked)
	if errors.Is(err, sql.ErrNoRows) {
		return a.refreshPersonAvatar(ctx, chatJID)
	} else if err != nil {
		return false, err
	}
	cached := a.avatarPath(chatJID, known)
	if _, err := os.Stat(cached); err != nil {
		known, cached = "", "" // The file is gone; fetch it again.
	}
	if time.Since(time.UnixMilli(checked)) < avatarRecheck && (known == "" || cached != "") {
		return false, nil
	}

	jid, err := types.ParseJID(chatJID)
	if err != nil {
		return false, err
	}
	// With the known id the server only answers if the picture changed.
	info, err := a.client.GetProfilePictureInfo(ctx, jid, &whatsmeow.GetProfilePictureParams{Preview: true, ExistingID: known})
	id := known
	switch {
	case errors.Is(err, whatsmeow.ErrProfilePictureNotSet), errors.Is(err, whatsmeow.ErrProfilePictureUnauthorized):
		id = ""
	case err != nil:
		return false, err
	case info != nil:
		if err := a.saveAvatar(info.URL, a.avatarPath(chatJID, info.ID)); err != nil {
			return false, err
		}
		id = info.ID
	}
	if id != known && cached != "" {
		os.Remove(cached)
	}
	_, err = a.db.ExecContext(ctx, `UPDATE wassup_chats SET avatar_id = ?, avatar_checked_ms = ? WHERE jid = ?`,
		id, time.Now().UnixMilli(), chatJID)
	return id != known, err
}

// personAvatar is the cached picture of anyone, found by its name, as people
// without a chat here have no record of it. It is empty when there is none.
func (a *account) personAvatar(jid string) string {
	// The picture's id is hexadecimal, so a pattern has only this wildcard.
	pattern := strings.TrimSuffix(a.avatarPath(jid, "x"), "78.jpg")
	if pattern == "" {
		return ""
	}
	found, _ := filepath.Glob(pattern + "*.jpg")
	if len(found) == 0 {
		return ""
	}
	return found[0]
}

// refreshPersonAvatar is refreshAvatar for a person without a chat here. The
// picture's file tells when it was checked.
func (a *account) refreshPersonAvatar(ctx context.Context, person string) (bool, error) {
	jid, err := types.ParseJID(person)
	if err != nil {
		return false, err
	}
	cached := a.personAvatar(person)
	if info, err := os.Stat(cached); err == nil && time.Since(info.ModTime()) < avatarRecheck {
		return false, nil
	}
	info, err := a.client.GetProfilePictureInfo(ctx, jid, &whatsmeow.GetProfilePictureParams{Preview: true})
	if errors.Is(err, whatsmeow.ErrProfilePictureNotSet) || errors.Is(err, whatsmeow.ErrProfilePictureUnauthorized) {
		return cached != "", os.RemoveAll(cached)
	} else if err != nil || info == nil {
		return false, err
	}
	path := a.avatarPath(person, info.ID)
	if err := a.saveAvatar(info.URL, path); err != nil {
		return false, err
	}
	if cached != "" && cached != path {
		os.Remove(cached)
	}
	return cached != path, nil
}

// forgetAvatar makes the next request ask the server again; called when a
// chat's picture changes.
func (a *account) forgetAvatar(ctx context.Context, chatJID string) error {
	_, err := a.db.ExecContext(ctx, `UPDATE wassup_chats SET avatar_checked_ms = 0 WHERE jid = ?`, chatJID)
	return err
}

func (a *account) saveAvatar(url, dest string) error {
	resp, err := avatarClient.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("picture download: %s", resp.Status)
	}
	tmp, err := os.CreateTemp(a.avatarDir, ".avatar-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	n, err := io.Copy(tmp, io.LimitReader(resp.Body, avatarMaxBytes+1))
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil && n > avatarMaxBytes {
		err = errors.New("picture is too big")
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dest)
}

// channelPictureHost serves the pictures of channels, which the server gives
// as a path.
const channelPictureHost = "https://mmg.whatsapp.net"

// fetchChannel gives a channel the name and picture the server has, and
// tells every UI when they changed. A profile picture request does not work
// for channels, so they are read from the channel's info.
func (d *daemon) fetchChannel(a *account, jid types.JID) {
	a.inBackground("channel/"+jid.String(), func() {
		ctx := context.Background()
		if !a.client.IsLoggedIn() {
			return
		}
		var name, known string
		var checked int64
		err := a.db.QueryRowContext(ctx, `SELECT name, avatar_id, avatar_checked_ms FROM wassup_chats WHERE jid = ?`,
			jid.String()).Scan(&name, &known, &checked)
		if err != nil {
			return
		}
		cached := a.avatarPath(jid.String(), known)
		if _, err := os.Stat(cached); err != nil {
			known, cached = "", ""
		}
		if name != "" && time.Since(time.UnixMilli(checked)) < avatarRecheck && (known != "" || checked > 0) {
			return
		}
		channel, err := a.client.GetNewsletterInfo(ctx, jid)
		if err != nil {
			a.log.Warn("channel info", "chat", jid, "err", err)
			return
		}
		meta := channel.ThreadMeta
		if name == "" {
			name = meta.Name.Text
		}
		id := known
		picture := meta.Preview
		if picture.URL == "" && picture.DirectPath != "" {
			picture.URL = channelPictureHost + picture.DirectPath
		}
		if picture.URL != "" && picture.ID != "" && picture.ID != known {
			if err := a.saveAvatar(picture.URL, a.avatarPath(jid.String(), picture.ID)); err != nil {
				a.log.Warn("channel picture", "chat", jid, "err", err)
				return
			}
			id = picture.ID
			if cached != "" {
				os.Remove(cached)
			}
		} else if picture.ID == "" {
			a.log.Debug("channel without picture", "chat", jid, "url", picture.URL != "", "path", picture.DirectPath != "")
		}
		if _, err := a.db.ExecContext(ctx, `UPDATE wassup_chats SET name = ?, avatar_id = ?, avatar_checked_ms = ? WHERE jid = ?`,
			name, id, time.Now().UnixMilli(), jid.String()); err != nil {
			a.log.Warn("channel info", "chat", jid, "err", err)
			return
		}
		chat, err := a.scanChat(ctx, a.db.QueryRowContext(ctx, chatQuery+` WHERE jid = ?`, jid.String()))
		if err != nil {
			a.log.Warn("channel info", "chat", jid, "err", err)
			return
		}
		d.broadcast(&ipc.Event{Kind: &ipc.Event_ChatChanged{ChatChanged: a.named(ctx, chat)}})
	})
}
