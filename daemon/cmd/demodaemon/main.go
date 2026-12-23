// Command demodaemon answers the UI with an invented account, for screenshots:
// nothing here is real, and nothing reaches WhatsApp.
//
//	XDG_RUNTIME_DIR=... go run ./cmd/demodaemon -media <dir with summit.jpg and link.jpg>
package main

import (
	"bufio"
	"flag"
	"log"
	"math"
	"net"
	"os"
	"path/filepath"
	"time"

	"google.golang.org/protobuf/encoding/protodelim"

	"github.com/MawCeron/Wassup/daemon/ipc"
)

const (
	account = "demo"
	me      = "15550100000@s.whatsapp.net"
	ana     = "15550100101@s.whatsapp.net"
	luis    = "15550100102@s.whatsapp.net"
	marta   = "15550100103@s.whatsapp.net"
	hikers  = "120363000000000010@g.us"
)

var media, sticker string

func main() {
	flag.StringVar(&media, "media", ".", "directory with the pictures")
	flag.StringVar(&sticker, "sticker", "", "a WebP sticker to show as the group's newest message")
	flag.Parse()
	path := filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "wassup.sock")
	os.Remove(path)
	l, err := net.Listen("unix", path)
	if err != nil {
		log.Fatal(err)
	}
	for {
		conn, err := l.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go serve(conn)
	}
}

func serve(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	for {
		var req ipc.Request
		if err := protodelim.UnmarshalFrom(r, &req); err != nil {
			return
		}
		ev := &ipc.Event{RequestId: req.GetId(), Kind: &ipc.Event_Ack{Ack: &ipc.Ack{}}}
		switch req.Kind.(type) {
		case *ipc.Request_ListAccounts:
			ev.Kind = &ipc.Event_Accounts{Accounts: &ipc.AccountList{Accounts: []*ipc.Account{{
				Id: account, Jid: me, PushName: "Sam", State: ipc.ConnectionState_CONNECTION_STATE_CONNECTED,
				AvatarPath: filepath.Join(media, "avatar-sam.jpg"),
			}}}}
		case *ipc.Request_GetSettings:
			ev.Kind = &ipc.Event_Settings{Settings: &ipc.Settings{MediaCacheMb: 500, LinkPreviews: true}}
		case *ipc.Request_ListChats:
			ev.Kind = &ipc.Event_Chats{Chats: &ipc.ChatList{Chats: chats()}}
		case *ipc.Request_ListMessages:
			var list []*ipc.Message
			if req.GetListMessages().GetChatJid() == hikers && req.GetListMessages().GetBeforeId() == "" {
				list = hikerMessages()
				if sticker != "" {
					list = append([]*ipc.Message{stickerMessage()}, list...)
				}
			}
			ev.Kind = &ipc.Event_Messages{Messages: &ipc.MessageList{Messages: list}}
		case *ipc.Request_ListStickers:
			ev.Kind = &ipc.Event_Stickers{Stickers: &ipc.StickerList{}}
		case *ipc.Request_SearchMessages:
			ev.Kind = &ipc.Event_Messages{Messages: &ipc.MessageList{}}
		}
		if _, err := protodelim.MarshalTo(conn, ev); err != nil {
			return
		}
	}
}

// at is a time of the day today, "15:04", so the scene looks the same whenever it is run.
func at(clock string) int64 {
	t, err := time.ParseInLocation("15:04", clock, time.Local)
	if err != nil {
		log.Fatal(err)
	}
	now := time.Now()
	return time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, time.Local).UnixMilli()
}

func chats() []*ipc.Chat {
	read := ipc.MessageStatus_MESSAGE_STATUS_READ
	return []*ipc.Chat{
		{AccountId: account, Jid: hikers, Name: "Weekend hikers", IsGroup: true, LastMessageAtMs: at("10:20"),
			LastMessage: "Perfect, I'll bring the snacks 🥪", LastSenderName: "Luis Ortega"},
		{AccountId: account, Jid: ana, Name: "Ana Torres", UnreadCount: 2, LastMessageAtMs: at("10:24"),
			LastMessage: "Did you see the photos from last month?", AvatarPath: filepath.Join(media, "avatar-ana.jpg")},
		{AccountId: account, Jid: "120363000000000011@g.us", Name: "Family", IsGroup: true, UnreadCount: 5, LastMessageAtMs: at("10:02"),
			LastMessage: "Dinner at my place on Sunday?", LastSenderName: "Marta Ruiz"},
		{AccountId: account, Jid: luis, Name: "Luis Ortega", LastMessageAtMs: at("09:30"),
			LastMessage: "Sounds good, see you at 8", LastFromMe: true, LastStatus: read,
			AvatarPath: filepath.Join(media, "avatar-luis.jpg")},
		{AccountId: account, Jid: "120363000000000012@g.us", Name: "Book club", IsGroup: true, LastMessageAtMs: at("08:47"),
			LastMessage: "Next one is The Overstory 📚", LastSenderName: "Camila Reyes"},
		{AccountId: account, Jid: "15550100104@s.whatsapp.net", Name: "Camila Reyes", LastMessageAtMs: at("08:15"),
			LastMessage: "👍"},
		{AccountId: account, Jid: "15550100105@s.whatsapp.net", Name: "Dr. Silva's office", LastMessageAtMs: at("08:02"),
			LastMessage: "Your appointment is confirmed for Thursday at 10:30"},
		// A channel and a locked chat, so their chips show, and the dots that
		// tell the chats that are not on screen have unread messages.
		{AccountId: account, Jid: "120363000000000020@newsletter", Name: "Trail news", IsChannel: true, UnreadCount: 3,
			LastMessageAtMs: at("07:30"), LastMessage: "A new route opened near the lake"},
		{AccountId: account, Jid: "15550100106@s.whatsapp.net", Name: "Private notes", Locked: true, UnreadCount: 1,
			LastMessageAtMs: at("07:10")},
	}
}

// hikerMessages are the open chat's, newest first.
func hikerMessages() []*ipc.Message {
	read := ipc.MessageStatus_MESSAGE_STATUS_READ
	m := func(id, sender, clock, text string) *ipc.Message {
		msg := &ipc.Message{AccountId: account, ChatJid: hikers, Id: id, SenderJid: sender, FromMe: sender == me,
			TimestampMs: at(clock), Text: text}
		switch sender {
		case ana:
			msg.SenderName = "Ana Torres"
		case luis:
			msg.SenderName = "Luis Ortega"
		case marta:
			msg.SenderName = "Marta Ruiz"
		default:
			msg.Status = read
		}
		return msg
	}
	driving := m("m3", me, "09:18", "I can take four people. Leaving at 6:30 from the plaza.")
	driving.Reactions = []*ipc.Reaction{{Emoji: "👍", Count: 3}}
	reply := m("m4", ana, "09:25", "Count me in! Should I bring coffee?")
	reply.Quote = &ipc.Quote{MessageId: "m3", SenderJid: me, FromMe: true, Text: driving.Text}
	photo := m("m5", marta, "09:40", "Last month from the summit 😍")
	photo.Media = &ipc.Media{Kind: ipc.MediaKind_MEDIA_KIND_IMAGE, Path: filepath.Join(media, "summit.jpg"), Width: 1200, Height: 800}
	photo.Reactions = []*ipc.Reaction{{Emoji: "❤️", Count: 4}}
	mention := m("m6", me, "09:52", "Nice! @15550100101 could you bring the trail map?")
	mention.Mentions = []*ipc.Mention{{Token: "15550100101", Name: "Ana Torres"}}
	forecast := m("m7", ana, "09:55", "On it. Here's the forecast for the weekend: https://example.org/forecast")
	forecast.Link = &ipc.LinkPreview{Url: "https://example.org/forecast", Title: "Weekend forecast: clear skies",
		Description: "Sunny with a light wind, 18°C at the summit.", ThumbnailPath: filepath.Join(media, "link.jpg")}
	// A voice note with its waveform, a message passed on from another chat,
	// one that was deleted, and a reply to the photo, edited after it was sent.
	voice := m("m9", ana, "09:58", "")
	voice.Media = &ipc.Media{Kind: ipc.MediaKind_MEDIA_KIND_AUDIO, VoiceNote: true, DurationSeconds: 12, Waveform: waveform()}
	passed := m("m10", marta, "10:05", "Trail conditions from the park rangers: all routes are open until Sunday.")
	passed.ForwardingScore = 1
	deleted := m("m11", luis, "10:08", "")
	deleted.Deleted = true
	thanks := m("m12", me, "10:12", "Great shot! Can you send me the original?")
	thanks.Edited = true
	thanks.Quote = &ipc.Quote{MessageId: "m5", SenderJid: marta, SenderName: "Marta Ruiz", Kind: ipc.MediaKind_MEDIA_KIND_IMAGE}
	poll := m("m13", marta, "10:16", "Where do we stop for lunch?")
	poll.Poll = &ipc.Poll{Selectable: 1, Options: []*ipc.PollOption{
		{Name: "At the summit", Votes: 3, Mine: true, Voters: []*ipc.Participant{
			{Jid: ana, Name: "Ana Torres", AvatarPath: filepath.Join(media, "avatar-ana.jpg")},
			{Jid: luis, Name: "Luis Ortega", AvatarPath: filepath.Join(media, "avatar-luis.jpg")},
		}},
		{Name: "By the creek", Votes: 1, Voters: []*ipc.Participant{
			{Jid: marta, Name: "Marta Ruiz", AvatarPath: filepath.Join(media, "avatar-marta.jpg")},
		}},
	}}
	snacks := m("m8", luis, "10:20", "Perfect, I'll bring the snacks 🥪")
	snacks.Quote = &ipc.Quote{MessageId: "m6", SenderJid: me, FromMe: true, Text: "Nice! @Ana Torres could you bring the trail map?"}
	return []*ipc.Message{
		snacks,
		poll,
		thanks,
		deleted,
		passed,
		voice,
		forecast,
		mention,
		photo,
		reply,
		driving,
		m("m2", marta, "09:14", "Great news. Who's driving on Saturday?"),
		m("m1", luis, "09:12", "The trail is dry after yesterday's rain, and the creek crossing is easy again."),
	}
}

// stickerMessage is only for testing packages: the screenshots do without it.
func stickerMessage() *ipc.Message {
	return &ipc.Message{AccountId: account, ChatJid: hikers, Id: "m13", SenderJid: luis, SenderName: "Luis Ortega",
		TimestampMs: at("10:21"), Media: &ipc.Media{Kind: ipc.MediaKind_MEDIA_KIND_STICKER, Path: sticker, Width: 512, Height: 512}}
}

// waveform is a voice note's loudness along its length, 64 values from 0 to 100:
// a few phrases with pauses between them.
func waveform() []byte {
	out := make([]byte, 64)
	for i := range out {
		phrase := math.Abs(math.Sin(float64(i) / 9.0))
		pause := 1.0
		if i%21 > 16 {
			pause = 0.08
		}
		out[i] = byte(8 + 85*phrase*pause*(0.55+0.45*math.Abs(math.Sin(float64(i)*1.7))))
	}
	return out
}
