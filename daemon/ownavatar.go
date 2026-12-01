package main

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"

	"github.com/MawCeron/Wassup/daemon/ipc"
)

// ownAvatarKey is where the picture id and when it was last checked are kept:
// the user has no chat with themselves, so the chat table cannot hold them.
const ownAvatarKey = "own_avatar"

// ownAvatar reads what is kept about the user's own picture: its id, and when
// the server was last asked. The id is empty when there is no picture.
func (a *account) ownAvatar(ctx context.Context) (id string, checked time.Time) {
	var value string
	a.db.QueryRowContext(ctx, `SELECT value FROM wassup_meta WHERE key = ?`, ownAvatarKey).Scan(&value)
	id, ms, _ := strings.Cut(value, "|")
	n, _ := strconv.ParseInt(ms, 10, 64)
	return id, time.UnixMilli(n)
}

// ownAvatarPath is the cached picture of the user's own profile, or "".
func (a *account) ownAvatarPath(ctx context.Context) string {
	jid := a.client.Store.ID
	if jid == nil {
		return ""
	}
	id, _ := a.ownAvatar(ctx)
	path := a.avatarPath(jid.ToNonAD().String(), id)
	if path == "" {
		return ""
	}
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	return path
}

// fetchOwnAvatar checks the user's own picture in the background, and tells
// every UI when a new one is cached.
func (d *daemon) fetchOwnAvatar(a *account) {
	a.inBackground("avatar/own", func() {
		changed, err := a.refreshOwnAvatar(context.Background())
		if err != nil {
			a.log.Warn("fetch own avatar", "err", err)
			return
		}
		if changed {
			d.broadcast(&ipc.Event{Kind: &ipc.Event_AccountChanged{AccountChanged: a.info()}})
		}
	})
}

// refreshOwnAvatar asks the server for the user's picture unless it was
// checked recently, and reports whether the cached picture changed.
func (a *account) refreshOwnAvatar(ctx context.Context) (bool, error) {
	if !a.client.IsLoggedIn() || a.client.Store.ID == nil {
		return false, nil
	}
	jid := a.client.Store.ID.ToNonAD()
	known, checked := a.ownAvatar(ctx)
	cached := a.avatarPath(jid.String(), known)
	if _, err := os.Stat(cached); err != nil {
		known, cached = "", "" // The file is gone; fetch it again.
	}
	if time.Since(checked) < avatarRecheck && (known == "" || cached != "") {
		return false, nil
	}
	info, err := a.client.GetProfilePictureInfo(ctx, jid, &whatsmeow.GetProfilePictureParams{Preview: true, ExistingID: known})
	id := known
	switch {
	case errors.Is(err, whatsmeow.ErrProfilePictureNotSet), errors.Is(err, whatsmeow.ErrProfilePictureUnauthorized):
		id = ""
	case err != nil:
		return false, err
	case info != nil:
		if err := a.saveAvatar(info.URL, a.avatarPath(jid.String(), info.ID)); err != nil {
			return false, err
		}
		id = info.ID
	}
	if id != known && cached != "" {
		os.Remove(cached)
	}
	_, err = a.db.ExecContext(ctx, `INSERT OR REPLACE INTO wassup_meta (key, value) VALUES (?, ?)`,
		ownAvatarKey, id+"|"+strconv.FormatInt(time.Now().UnixMilli(), 10))
	return id != known, err
}
