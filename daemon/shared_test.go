package main

import (
	"context"
	"math"
	"os"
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
	if !proto.Equal(&ipc.Message{Text: saved.Text, Contacts: saved.Contacts, Place: saved.Place}, &ipc.Message{Text: read.Text, Contacts: read.Contacts, Place: read.Place}) || saved.Media != nil || read.Media != nil {
		t.Fatalf("%s: received %v, read %v", id, saved, read)
	}
	return read
}

func TestReceivedContacts(t *testing.T) {
	a := testAccount(t)
	m := saveShared(t, a, "one", &waE2E.Message{ContactMessage: contact("Ana Ruiz", anaCard)})
	want := []*ipc.SharedContact{{Name: "Ana Ruiz", Phone: "+1 555-010-0000", ChatJid: "15550100000@s.whatsapp.net"},
		// Not known to have WhatsApp: the number can still be copied.
		{Name: "Ana Ruiz", Phone: "+1 555 010 0001"}}
	if !proto.Equal(&ipc.Message{Text: m.Text, Contacts: m.Contacts}, &ipc.Message{Text: "Ana Ruiz", Contacts: want}) {
		t.Fatalf("%v", m)
	}

	m = saveShared(t, a, "many", &waE2E.Message{ContactsArrayMessage: &waE2E.ContactsArrayMessage{Contacts: []*waE2E.ContactMessage{
		contact("", anaCard), contact("No card", "")}}})
	if m.Text != "Ana Ruiz\nNo card" || len(m.Contacts) != 3 || !proto.Equal(m.Contacts[2], &ipc.SharedContact{Name: "No card"}) {
		t.Fatalf("several: %v", m)
	}
	if m = saveShared(t, a, "bare", &waE2E.Message{ContactMessage: contact("", "")}); m.Text != "Contact" || len(m.Contacts) != 1 {
		t.Fatalf("nameless: %v", m)
	}
}

func TestReceivedLocations(t *testing.T) {
	a := testAccount(t)
	a.mediaDir = t.TempDir()
	m := saveShared(t, a, "place", &waE2E.Message{LocationMessage: &waE2E.LocationMessage{
		DegreesLatitude: proto.Float64(19.4326), DegreesLongitude: proto.Float64(-99.1332), URL: proto.String("file:///etc/passwd"),
		Name: proto.String("Central Café"), Address: proto.String("Main Street 1"), JPEGThumbnail: []byte("jpeg")}})
	if m.Text != "Central Café\nMain Street 1" || m.Place.GetPicturePath() == "" || m.Place.GetName() != "Central Café" ||
		m.Place.GetAddress() != "Main Street 1" || m.Place.GetLatitude() != 19.4326 || m.Place.GetLongitude() != -99.1332 || m.Place.GetLive() {
		t.Fatalf("%v", m)
	}
	m = saveShared(t, a, "live", &waE2E.Message{LiveLocationMessage: &waE2E.LiveLocationMessage{
		DegreesLatitude: proto.Float64(1), DegreesLongitude: proto.Float64(2), Caption: proto.String("On my way")}})
	if m.Text != "On my way" || m.Place.GetComment() != "On my way" || !m.Place.GetLive() || m.Place.GetLongitude() != 2 {
		t.Fatalf("live: %v", m)
	}
	// No coordinates, or impossible ones: nothing to open.
	for id, l := range map[string]*waE2E.LocationMessage{"none": {}, "far": {DegreesLatitude: proto.Float64(91), DegreesLongitude: proto.Float64(0)}} {
		if m = saveShared(t, a, id, &waE2E.Message{LocationMessage: l}); m.Text != "Location" || m.Place == nil || m.Place.Latitude != nil || m.Place.Longitude != nil {
			t.Fatalf("%s: %v", id, m)
		}
	}
}

func TestPersonAvatarIsFoundWithoutAChat(t *testing.T) {
	a := testAccount(t)
	ana, luis := "15550100000@s.whatsapp.net", "15550100001@s.whatsapp.net"
	if got := a.personAvatar(ana); got != "" {
		t.Fatalf("no cache: %q", got)
	}
	a.avatarDir = t.TempDir()
	path := a.avatarPath(ana, "123")
	if err := os.WriteFile(path, []byte("jpeg"), 0o600); err != nil {
		t.Fatal(err)
	}
	if a.personAvatar(ana) != path || a.personAvatar(luis) != "" {
		t.Fatalf("%q %q", a.personAvatar(ana), a.personAvatar(luis))
	}
	m := saveShared(t, a, "one", &waE2E.Message{ContactMessage: contact("Ana Ruiz", anaCard)})
	if m.Contacts[0].AvatarPath != path || m.Contacts[1].AvatarPath != "" {
		t.Fatalf("%v", m.Contacts)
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
	lid, pn types.JID
}

func (k knownLID) GetPNForLID(context.Context, types.JID) (types.JID, error) { return k.pn, nil }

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
	if err != nil || m.Text != "" || len(m.Contacts) != 0 {
		t.Fatalf("%v %v", m, err)
	}
}

func TestNewChatWithAHiddenIDIsNamedByItsNumber(t *testing.T) {
	a := testAccount(t)
	pn, lid := types.NewJID("15550100000", types.DefaultUserServer), types.NewJID("99", types.HiddenUserServer)
	a.client.Store.LIDs = knownLID{lid: lid, pn: pn}
	_, chat, err := a.saveMessage(context.Background(), &events.Message{Message: &waE2E.Message{Conversation: proto.String("hi")},
		Info: types.MessageInfo{ID: "m", Timestamp: time.Now(), MessageSource: types.MessageSource{Chat: lid, Sender: pn, IsFromMe: true}}})
	if err != nil || chat.Name != "+15550100000" {
		t.Fatalf("%v %v", chat, err)
	}
}

// addressBook is a contact store with only these people.
type addressBook struct {
	store.ContactStore
	people map[types.JID]types.ContactInfo
}

func (b addressBook) GetAllContacts(context.Context) (map[types.JID]types.ContactInfo, error) {
	return b.people, nil
}

func (b addressBook) GetContact(_ context.Context, jid types.JID) (types.ContactInfo, error) {
	return b.people[jid], nil
}

func TestSendingContacts(t *testing.T) {
	a := testAccount(t)
	ctx := context.Background()
	ana, luis := types.NewJID("15550100000", types.DefaultUserServer), types.NewJID("15550100001", types.DefaultUserServer)
	a.client.Store.Contacts = addressBook{people: map[types.JID]types.ContactInfo{
		luis: {Found: true, FirstName: "luis"},
		ana:  {Found: true, FullName: "Ana, Ruiz; \\ Co\nTEL:1"},
		types.NewJID("15550100002", types.DefaultUserServer): {Found: true, PushName: "Met in a group"},
		types.NewJID("99", types.HiddenUserServer):           {Found: true, FullName: "No number"},
	}}
	people, err := a.listContacts(ctx)
	if err != nil || len(people) != 2 || people[0].Jid != ana.String() || people[1].Name != "luis" {
		t.Fatalf("%v %v", people, err)
	}

	one, err := a.contactsContent(ctx, []string{ana.String()})
	if err != nil {
		t.Fatal(err)
	}
	// What is written is read back whole, and a name adds no lines of its own.
	name, phones := readCard(one.GetContactMessage().GetVcard())
	if name != `Ana, Ruiz; \ Co TEL:1` || len(phones) != 1 || phones[0] != (cardPhone{"+15550100000", "15550100000"}) {
		t.Fatalf("%q %v", name, phones)
	}
	if card := one.GetContactMessage().GetVcard(); !strings.Contains(card, `FN:Ana\, Ruiz\; \\ Co TEL:1`+"\n") {
		t.Fatalf("not escaped: %s", card)
	}
	two, err := a.contactsContent(ctx, []string{ana.String(), luis.String()})
	if err != nil || len(two.GetContactsArrayMessage().GetContacts()) != 2 || two.GetContactsArrayMessage().GetDisplayName() != "2 contacts" {
		t.Fatalf("%v %v", two, err)
	}
	if withExpiration(two, 60).GetContactsArrayMessage().GetContextInfo().GetExpiration() != 60 {
		t.Fatal("it does not follow the chat's timer")
	}
	for _, bad := range [][]string{nil, {"99@lid"}, {"1@g.us"}, {"@s.whatsapp.net"}} {
		if m, err := a.contactsContent(ctx, bad); err == nil {
			t.Fatalf("%v: %v", bad, m)
		}
	}
}

func TestSendingLocations(t *testing.T) {
	m, err := locationContent(19.4326, -99.1332, " Central Café ")
	if l := m.GetLocationMessage(); err != nil || l.GetDegreesLatitude() != 19.4326 || l.GetDegreesLongitude() != -99.1332 || l.GetName() != "Central Café" {
		t.Fatalf("%v %v", m, err)
	}
	if withExpiration(m, 60).GetLocationMessage().GetContextInfo().GetExpiration() != 60 {
		t.Fatal("it does not follow the chat's timer")
	}
	if m, err = locationContent(1, 2, ""); err != nil || m.GetLocationMessage().Name != nil {
		t.Fatalf("%v %v", m, err)
	}
	for _, bad := range [][2]float64{{91, 0}, {0, -181}, {math.NaN(), 0}, {0, math.Inf(1)}} {
		if m, err := locationContent(bad[0], bad[1], ""); err == nil {
			t.Fatalf("%v: %v", bad, m)
		}
	}
}
