package main

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"

	"github.com/MawCeron/Wassup/daemon/ipc"
)

// recentGifs is how many GIFs the picker offers.
const recentGifs = 48

// listGifs returns the GIFs the user sent most recently, one per file. One
// that can be shown neither from its file nor from a still is left out: its
// cell would be empty.
func (a *account) listGifs(ctx context.Context) ([]*ipc.Gif, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT chat_jid, id, media FROM wassup_messages
		WHERE media IS NOT NULL AND from_me = 1 AND NOT deleted ORDER BY timestamp_ms DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	var gifs []*ipc.Gif
	for rows.Next() && len(gifs) < recentGifs {
		var chat, id string
		var blob []byte
		if err := rows.Scan(&chat, &id, &blob); err != nil {
			return nil, err
		}
		var m waE2E.Message
		if proto.Unmarshal(blob, &m) != nil || !m.GetVideoMessage().GetGifPlayback() {
			continue
		}
		key := hex.EncodeToString(m.GetVideoMessage().GetFileSHA256())
		if seen[key] {
			continue
		}
		media := a.ipcMedia(blob)
		if media.GetPath() == "" && media.GetThumbnailPath() == "" {
			continue
		}
		seen[key] = true
		gifs = append(gifs, &ipc.Gif{ChatJid: chat, MessageId: id, Path: media.GetPath(), ThumbnailPath: media.GetThumbnailPath()})
	}
	return gifs, rows.Err()
}

// sendGif sends a GIF from an earlier message again. The file is already on
// WhatsApp's servers, so nothing is uploaded.
func (a *account) sendGif(ctx context.Context, chat, sourceChat, sourceID string) (*ipc.Message, *ipc.Chat, error) {
	var blob []byte
	err := a.db.QueryRowContext(ctx, `SELECT media FROM wassup_messages WHERE chat_jid = ? AND id = ?`,
		sourceChat, sourceID).Scan(&blob)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, errors.New("unknown GIF")
	} else if err != nil {
		return nil, nil, err
	}
	var m waE2E.Message
	if err := proto.Unmarshal(blob, &m); err != nil || !m.GetVideoMessage().GetGifPlayback() {
		return nil, nil, errors.New("not a GIF")
	}
	video := proto.Clone(m.GetVideoMessage()).(*waE2E.VideoMessage)
	video.ContextInfo, video.Caption = nil, nil // Not a reply or forward of the original.
	return a.send(ctx, chat, &waE2E.Message{VideoMessage: video})
}
