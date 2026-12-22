package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/MawCeron/Wassup/daemon/ipc"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func contact(name, vcard string) *waE2E.ContactMessage {
	return &waE2E.ContactMessage{DisplayName: proto.String(name), Vcard: proto.String(vcard)}
}

const anaCard = "BEGIN:VCARD\r\nVERSION:3.0\r\nN:Ruiz;Ana;;;\r\nFN:Ana Ruiz\r\n" +
	"item1.TEL;waid=15550100000:+1 555-010\r\n -0000\r\nTEL;type=WORK:+1 555 010 0001 <b>\r\nEND:VCARD"

// saveShared stores a received message and returns it as the UI reads it.
func saveShared(t *testing.T, a *account, id string, content *waE2E.Message) *ipc.Message {
	t.Helper()
	ctx, from := context.Background(), types.NewJID("15550109999", types.DefaultUserServer)
	saved, _, err := a.saveMessage(ctx, &events.Message{Message: content, Info: types.MessageInfo{
		ID: id, Timestamp: time.Now(), MessageSource: types.MessageSource{Chat: from, Sender: from}}})
	if err != nil || saved == nil {
		t.Fatalf("%s: %v %v", id, saved, err)
	}
	read, err := a.message(ctx, from.String(), id)
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(&ipc.Message{Text: saved.Text, Options: saved.Options}, &ipc.Message{Text: read.Text, Options: read.Options}) || saved.Media != nil || read.Media != nil {
		t.Fatalf("%s: received %v, read %v", id, saved, read)
	}
	return read
}

func TestReceivedContacts(t *testing.T) {
	a := testAccount(t)
	m := saveShared(t, a, "one", &waE2E.Message{ContactMessage: contact("Ana Ruiz", anaCard)})
	if m.Text != "Ana Ruiz" || len(m.Options) != 3 {
		t.Fatalf("%q %v", m.Text, m.Options)
	}
	if o := m.Options[0]; o.ChatJid != "15550100000@s.whatsapp.net" || o.Description != "+1 555-010-0000" {
		t.Fatalf("message: %v", o)
	}
	// Only the first number has WhatsApp; the other can still be copied.
	if m.Options[1].Code != "+1 555-010-0000" || m.Options[2].Code != "+1 555 010 0001" || m.Options[2].ChatJid != "" {
		t.Fatalf("numbers: %v", m.Options)
	}

	m = saveShared(t, a, "many", &waE2E.Message{ContactsArrayMessage: &waE2E.ContactsArrayMessage{Contacts: []*waE2E.ContactMessage{
		contact("", anaCard), contact("No card", "")}}})
	if m.Text != "Ana Ruiz\nNo card" || !strings.HasPrefix(m.Options[0].Description, "Ana Ruiz") {
		t.Fatalf("several: %q %v", m.Text, m.Options)
	}
	if m = saveShared(t, a, "bare", &waE2E.Message{ContactMessage: contact("", "")}); m.Text != "Contact" || len(m.Options) != 0 {
		t.Fatalf("nameless: %q %v", m.Text, m.Options)
	}
}

func TestReceivedLocations(t *testing.T) {
	a := testAccount(t)
	a.mediaDir = t.TempDir()
	place := &waE2E.Message{LocationMessage: &waE2E.LocationMessage{
		DegreesLatitude: proto.Float64(19.4326), DegreesLongitude: proto.Float64(-99.1332), URL: proto.String("file:///etc/passwd"),
		Name: proto.String("Central Café"), Address: proto.String("Main Street 1"), JPEGThumbnail: []byte("jpeg")}}
	m := saveShared(t, a, "place", place)
	if m.Text != "Central Café\nMain Street 1" || len(m.Options) != 1 || m.Options[0].PicturePath == "" ||
		m.Options[0].Url != "https://www.openstreetmap.org/?mlat=19.432600&mlon=-99.133200#map=17/19.432600/-99.133200" {
		t.Fatalf("%q %v", m.Text, m.Options)
	}
	if m = saveShared(t, a, "bare", &waE2E.Message{LocationMessage: &waE2E.LocationMessage{
		DegreesLatitude: proto.Float64(1), DegreesLongitude: proto.Float64(2)}}); m.Text != "Location" {
		t.Fatalf("nameless: %q", m.Text)
	}
	if m = saveShared(t, a, "live", &waE2E.Message{LiveLocationMessage: &waE2E.LiveLocationMessage{
		DegreesLatitude: proto.Float64(1), DegreesLongitude: proto.Float64(2), Caption: proto.String("On my way")}}); !strings.HasPrefix(m.Text, "On my way\n") || !strings.Contains(m.Text, "phone") || len(m.Options) != 1 {
		t.Fatalf("live: %q %v", m.Text, m.Options)
	}
	// No coordinates, or impossible ones: nothing to open.
	for id, l := range map[string]*waE2E.LocationMessage{"none": {}, "far": {DegreesLatitude: proto.Float64(91), DegreesLongitude: proto.Float64(0)}} {
		if m = saveShared(t, a, id, &waE2E.Message{LocationMessage: l}); m.Text != "Location" || len(m.Options) != 0 {
			t.Fatalf("%s: %q %v", id, m.Text, m.Options)
		}
	}
}

func TestSharedInListsAndQuotes(t *testing.T) {
	a := testAccount(t)
	ana := &waE2E.Message{ContactMessage: contact("Ana Ruiz", anaCard)}
	saveShared(t, a, "one", ana)
	chat, err := a.scanChat(context.Background(), a.db.QueryRow(chatQuery))
	if err != nil || chat.LastMessage != "[Contact] Ana Ruiz" {
		t.Fatalf("%v %v", chat, err)
	}
	if got := quotedText(ana); got != "Ana Ruiz" {
		t.Fatalf("quote: %q", got)
	}
	if got := sharedSummary(&waE2E.Message{LocationMessage: &waE2E.LocationMessage{}}); got != "[Location]" {
		t.Fatalf("location: %q", got)
	}
}

func TestForwardShared(t *testing.T) {
	blob, _ := proto.Marshal(&waE2E.Message{ContactMessage: contact("Ana Ruiz", anaCard)})
	m, err := forwardContent("Ana Ruiz", blob, nil, 0)
	if err != nil || m.GetContactMessage().GetVcard() != anaCard || !m.GetContactMessage().GetContextInfo().GetIsForwarded() {
		t.Fatalf("%v %v", m, err)
	}
	live, _ := ordinary(&waE2E.Message{LiveLocationMessage: &waE2E.LiveLocationMessage{DegreesLatitude: proto.Float64(1), DegreesLongitude: proto.Float64(2)}})
	blob, _ = proto.Marshal(live)
	// What is forwarded is a point, which nobody updates.
	if m, err = forwardContent("", blob, nil, 0); err != nil || m.GetLocationMessage().GetDegreesLongitude() != 2 || m.GetLocationMessage().GetIsLive() {
		t.Fatalf("%v %v", m, err)
	}
}

// knownLID gives every phone number the same hidden id.
type knownLID struct {
	store.LIDStore
	lid types.JID
}

func (k knownLID) GetLIDForPN(context.Context, types.JID) (types.JID, error) { return k.lid, nil }

func TestContactChatPrefersTheStoredOne(t *testing.T) {
	a := testAccount(t)
	ctx := context.Background()
	pn, lid := types.NewJID("15550100000", types.DefaultUserServer), types.NewJID("99", types.HiddenUserServer)
	a.client.Store.LIDs = knownLID{lid: lid}
	if got := a.contactChat(ctx, pn.User); got != pn.String() {
		t.Fatalf("no chat yet: %s", got)
	}
	if _, err := a.db.Exec(`INSERT INTO wassup_chats (jid, name, is_group) VALUES (?, '', 0)`, lid.String()); err != nil {
		t.Fatal(err)
	}
	if got := a.contactChat(ctx, pn.User); got != lid.String() {
		t.Fatalf("stored under the hidden id: %s", got)
	}
}

func TestDeletedSharedMessageKeepsNothing(t *testing.T) {
	a := testAccount(t)
	m := saveShared(t, a, "one", &waE2E.Message{ContactMessage: contact("Ana Ruiz", anaCard)})
	if err := a.markDeleted(context.Background(), m.ChatJid, m.Id); err != nil {
		t.Fatal(err)
	}
	m, err := a.message(context.Background(), m.ChatJid, m.Id)
	if err != nil || m.Text != "" || len(m.Options) != 0 {
		t.Fatalf("%v %v", m, err)
	}
}
