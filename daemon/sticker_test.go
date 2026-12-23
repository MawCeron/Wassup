package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"path/filepath"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"github.com/MawCeron/Wassup/daemon/ipc"
)

func TestListStickers(t *testing.T) {
	ctx := context.Background()
	accounts, err := openAccounts(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer closeAccounts(accounts)
	a := accounts[0]
	chat := types.NewJID("5215550000000", types.DefaultUserServer)
	save := func(id string, sec int, m *waE2E.Message) {
		t.Helper()
		_, _, err := a.saveMessage(ctx, &events.Message{
			Info: types.MessageInfo{
				MessageSource: types.MessageSource{Chat: chat, Sender: chat, IsFromMe: id != "received"},
				ID:            id,
				Timestamp:     time.Unix(int64(1_700_000_000+sec), 0),
			},
			Message: m,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	sticker := func(hash byte) *waE2E.Message {
		return &waE2E.Message{StickerMessage: &waE2E.StickerMessage{FileSHA256: []byte{hash}}}
	}
	save("old", 1, sticker(1))
	save("photo", 2, &waE2E.Message{ImageMessage: &waE2E.ImageMessage{FileSHA256: []byte{9}}})
	save("other", 3, sticker(2))
	save("again", 4, sticker(1)) // Same file as "old", sent again later.
	save("received", 5, sticker(3))

	got, err := a.listStickers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].MessageId != "again" || got[1].MessageId != "other" {
		t.Fatalf("stickers %v; want again, other (own stickers only)", got)
	}

	if _, _, err := a.sendSticker(ctx, chat.String(), chat.String(), "photo", ""); err == nil {
		t.Fatal("sent a photo as a sticker")
	}
}

func TestStickersWithSound(t *testing.T) {
	ctx := context.Background()
	a := testAccount(t)
	a.mediaDir = t.TempDir()
	hash := func(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }
	sticker := &waE2E.StickerMessage{FileSHA256: hash(1), DirectPath: proto.String("/s"),
		Audio: &waE2E.StickerMessage_AudioMessage{AudioMessage: &waE2E.AudioMessage{
			FileSHA256: hash(2), DirectPath: proto.String("/a"), MediaKey: hash(3), Mimetype: proto.String("audio/ogg; codecs=opus")}}}
	received := (&events.Message{RawMessage: &waE2E.Message{AudioStickerMessage: &waE2E.FutureProofMessage{
		Message: &waE2E.Message{StickerMessage: sticker}}}}).UnwrapRaw()
	received.Info = types.MessageInfo{ID: "s", Timestamp: time.Now(), MessageSource: types.MessageSource{Chat: ana, Sender: me, IsFromMe: true}}
	msg, _, err := a.saveMessage(ctx, received)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(a.mediaDir, hex.EncodeToString(hash(2))+".ogg")
	if msg.Media.GetKind() != ipc.MediaKind_MEDIA_KIND_STICKER || msg.Media.GetSoundPath() != want {
		t.Errorf("media %v, want the sound in %s", msg.Media, want)
	}

	// Sent again from recents, forwarded and as a favorite, it keeps its sound.
	again, err := a.stickerMessage(ctx, ana.String(), "s")
	if err != nil {
		t.Fatal(err)
	}
	blob, _ := proto.Marshal(&waE2E.Message{StickerMessage: again})
	forwarded, err := forwardContent("", blob, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	id, action, err := favoriteAction(again, true)
	if err != nil {
		t.Fatal(err)
	}
	a.onAppState(ctx, []string{appstate.IndexFavoriteSticker, id}, &waSyncAction.SyncActionValue{StickerAction: action})
	listed := func(favorite string) {
		t.Helper()
		if got, err := a.listStickers(ctx); err != nil || len(got) != 1 || !got[0].Sound || got[0].FavoriteId != favorite {
			t.Errorf("picker %v, %v; want one with sound, favorite %q", got, err, favorite)
		}
	}
	listed(id) // Hides the same recent sticker.
	favorite, err := a.favoriteSticker(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]*waE2E.StickerMessage{"recent": again, "forwarded": forwarded.StickerMessage, "favorite": favorite} {
		wire := onWire(&waE2E.Message{StickerMessage: s})
		if got := wire.GetAudioStickerMessage().GetMessage().GetStickerMessage().GetAudioMessage(); !proto.Equal(got, sticker.GetAudioMessage()) {
			t.Errorf("%s: sound %v", name, got)
		}
	}
	action.IsFavorite = proto.Bool(false)
	a.onAppState(ctx, []string{appstate.IndexFavoriteSticker, id}, &waSyncAction.SyncActionValue{StickerAction: action})
	listed("") // The recent one.
	silent := &waE2E.Message{StickerMessage: &waE2E.StickerMessage{FileSHA256: hash(1)}}
	if onWire(silent) != silent {
		t.Error("a silent sticker was wrapped")
	}
	if q := quoteOf(&waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{ContextInfo: &waE2E.ContextInfo{
		StanzaID: proto.String("s"), Participant: proto.String(ana.String()), QuotedMessage: received.RawMessage}}}); q.GetKind() != ipc.MediaKind_MEDIA_KIND_STICKER {
		t.Errorf("quote %v", q)
	}
}

func TestFavoriteStickers(t *testing.T) {
	ctx := context.Background()
	accounts, err := openAccounts(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer closeAccounts(accounts)
	a := accounts[0]
	favorite := func(id string, at int64, on bool) {
		a.onAppState(ctx, []string{appstate.IndexFavoriteSticker, id}, &waSyncAction.SyncActionValue{
			Timestamp:     proto.Int64(at),
			StickerAction: &waSyncAction.StickerAction{IsFavorite: proto.Bool(on), DirectPath: proto.String("/x")},
		})
	}
	id := func(b byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32)) }
	old, recent, removed := id(1), id(2), id(3)
	favorite(old, 1, true)
	favorite(recent, 2, true)
	favorite(removed, 3, true)
	favorite(removed, 4, false)
	favorite("not-a-hash", 5, true)                                             // Ignored.
	a.onAppState(ctx, []string{"pin_v1", "x"}, &waSyncAction.SyncActionValue{}) // Unrelated.

	got, err := a.listStickers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].FavoriteId != recent || got[1].FavoriteId != old {
		t.Fatalf("favorites %v; want recent, old", got)
	}
	// Built from its own upload, with the hash taken from the id.
	s, err := a.favoriteSticker(ctx, recent)
	if err != nil || len(s.GetFileSHA256()) != 32 || s.GetDirectPath() != "/x" {
		t.Fatalf("favorite sticker %v, %v", s, err)
	}
}

func TestAnimatedWebP(t *testing.T) {
	head := []byte("RIFF\x00\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x12\x00\x00\x00")
	if !animatedWebP(head) {
		t.Error("an animated sticker is taken for a still one")
	}
	head[20] = 0x10 // Only transparency.
	if animatedWebP(head) || animatedWebP([]byte("RIFF")) {
		t.Error("a still sticker is taken for an animated one")
	}
}
