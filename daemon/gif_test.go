package main

import (
	"context"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestListGifs(t *testing.T) {
	ctx := context.Background()
	accounts, err := openAccounts(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer closeAccounts(accounts)
	a := accounts[0]
	a.mediaDir = t.TempDir()
	chat := types.NewJID("5215550000000", types.DefaultUserServer)
	save := func(id string, sec int, fromMe bool, m *waE2E.Message) {
		t.Helper()
		_, _, err := a.saveMessage(ctx, &events.Message{
			Info: types.MessageInfo{
				MessageSource: types.MessageSource{Chat: chat, Sender: chat, IsFromMe: fromMe},
				ID:            id,
				Timestamp:     time.Unix(int64(1_700_000_000+sec), 0),
			},
			Message: m,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	video := func(hash byte, gif bool, still bool) *waE2E.Message {
		v := &waE2E.VideoMessage{FileSHA256: []byte{hash}, GifPlayback: proto.Bool(gif)}
		if still {
			v.JPEGThumbnail = []byte{0xff, 0xd8, hash}
		}
		return &waE2E.Message{VideoMessage: v}
	}
	save("old", 1, true, video(1, true, true))
	save("clip", 2, true, video(9, false, true))
	save("theirs", 3, false, video(2, true, true))
	save("blank", 4, true, video(3, true, false)) // No file and no still: an empty cell.
	save("again", 5, true, video(1, true, true))  // Same file as "old", sent again later.

	got, err := a.listGifs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].MessageId != "again" || got[0].ThumbnailPath == "" {
		t.Fatalf("gifs %v; want only again (sent, a GIF, with a still)", got)
	}

	if _, _, err := a.sendGif(ctx, chat.String(), chat.String(), "clip"); err == nil {
		t.Fatal("sent a plain video as a GIF")
	}
}
