package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/MawCeron/Wassup/daemon/ipc"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// sharedOf returns the contacts, the location or the poll of a message, as a message
// holding only that part, or nil for any other. It is stored like media, so
// that it can be forwarded whole.
func sharedOf(m *waE2E.Message) *waE2E.Message {
	switch {
	case m.GetContactMessage() != nil:
		return &waE2E.Message{ContactMessage: m.GetContactMessage()}
	case m.GetContactsArrayMessage() != nil:
		return &waE2E.Message{ContactsArrayMessage: m.GetContactsArrayMessage()}
	case m.GetLocationMessage() != nil:
		return &waE2E.Message{LocationMessage: m.GetLocationMessage()}
	case m.GetPollCreationMessage() != nil:
		return &waE2E.Message{PollCreationMessage: m.GetPollCreationMessage()}
	}
	return nil
}

// liveLocation turns the start of a live location into a location marked as
// such. Only the phone gets the updates that follow.
func liveLocation(l *waE2E.LiveLocationMessage) *waE2E.Message {
	return &waE2E.Message{LocationMessage: &waE2E.LocationMessage{
		DegreesLatitude: l.DegreesLatitude, DegreesLongitude: l.DegreesLongitude, IsLive: proto.Bool(true),
		Comment: l.Caption, JPEGThumbnail: l.GetJPEGThumbnail(), ContextInfo: l.GetContextInfo(),
	}}
}

func contactsIn(m *waE2E.Message) []*waE2E.ContactMessage {
	if c := m.GetContactMessage(); c != nil {
		return []*waE2E.ContactMessage{c}
	}
	return m.GetContactsArrayMessage().GetContacts()
}

// sharedText is what a shared message says: the names of its contacts, the
// name and address of its place, or the question of its poll. It is empty when there are none.
func sharedText(m *waE2E.Message) string {
	var lines []string
	add := func(line string) {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	for _, c := range contactsIn(m) {
		add(cardName(c))
	}
	l := m.GetLocationMessage()
	add(l.GetName())
	add(l.GetAddress())
	add(l.GetComment())
	add(m.GetPollCreationMessage().GetName())
	return strings.Join(lines, "\n")
}

// sharedSummary names a shared message on one line, or is empty for any other.
func sharedSummary(m *waE2E.Message) string {
	label := ""
	switch {
	case m.GetLocationMessage() != nil:
		label = tr("[Location]")
	case m.GetContactMessage() != nil, m.GetContactsArrayMessage() != nil:
		label = tr("[Contact]")
	case m.GetPollCreationMessage() != nil:
		label = tr("[Poll]")
	default:
		return ""
	}
	return strings.TrimSpace(label + " " + strings.ReplaceAll(sharedText(m), "\n", ", "))
}

// showShared fills in what the UI shows of a shared message: its people, its
// place or its poll, and a text when it has none.
func (a *account) showShared(ctx context.Context, msg *ipc.Message, m *waE2E.Message) {
	if l := m.GetLocationMessage(); l != nil {
		msg.Text = orLabel(msg.Text, tr("Location"))
		msg.Place = &ipc.Place{Name: strings.TrimSpace(l.GetName()), Address: strings.TrimSpace(l.GetAddress()),
			Comment: strings.TrimSpace(l.GetComment()), Live: l.GetIsLive(), PicturePath: a.cacheThumbnail(l.GetJPEGThumbnail())}
		if l.DegreesLatitude != nil && l.DegreesLongitude != nil && validPoint(l.GetDegreesLatitude(), l.GetDegreesLongitude()) {
			msg.Place.Latitude, msg.Place.Longitude = l.DegreesLatitude, l.DegreesLongitude
			if path := a.mapPath(l.GetDegreesLatitude(), l.GetDegreesLongitude()); a.maps.Load() && exists(path) {
				msg.Place.MapPath = path
			}
		}
		return
	}
	if p := m.GetPollCreationMessage(); p != nil {
		msg.Text = orLabel(msg.Text, tr("Poll"))
		var err error
		if msg.Poll, err = a.showPoll(ctx, msg, p, previewVoters); err != nil {
			a.log.Warn("read votes", "err", err)
		}
		return
	}
	msg.Text = orLabel(msg.Text, tr("Contact"))
	for _, c := range contactsIn(m) {
		_, phones := readCard(c.GetVcard())
		if len(phones) == 0 {
			phones = []cardPhone{{}}
		}
		for _, p := range phones {
			shown := &ipc.SharedContact{Name: cardName(c), Phone: p.number}
			if p.whatsapp != "" {
				shown.ChatJid = a.contactChat(ctx, p.whatsapp)
				shown.AvatarPath = a.personAvatar(shown.ChatJid)
			}
			msg.Contacts = append(msg.Contacts, shown)
		}
	}
}

// validPoint reports whether these are coordinates on Earth. NaN is not.
func validPoint(latitude, longitude float64) bool {
	return latitude >= -90 && latitude <= 90 && longitude >= -180 && longitude <= 180
}

type cardPhone struct {
	number string
	// The user part of its WhatsApp id; empty when the card gives none.
	whatsapp string
}

func cardName(c *waE2E.ContactMessage) string {
	name, _ := readCard(c.GetVcard())
	return strings.TrimSpace(orLabel(c.GetDisplayName(), name))
}

// readCard reads the name and the phone numbers of a vCard, the only parts
// that are shown.
func readCard(card string) (name string, phones []cardPhone) {
	card = strings.ReplaceAll(card, "\r\n", "\n")
	// A line that starts with a space continues the one before it.
	card = strings.NewReplacer("\n ", "", "\n\t", "").Replace(card)
	for _, line := range strings.Split(card, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		params := strings.Split(key, ";")
		property := strings.ToUpper(params[0][strings.LastIndex(params[0], ".")+1:]) // Without its group: "item1.TEL".
		switch property {
		case "FN":
			name = strings.NewReplacer(`\n`, " ", `\,`, ",", `\;`, ";", `\\`, `\`).Replace(value)
		case "TEL":
			p := cardPhone{number: strings.TrimSpace(keepRunes(value, "0123456789+*#()-. "))}
			for _, param := range params[1:] {
				if k, v, _ := strings.Cut(param, "="); strings.EqualFold(k, "waid") && v != "" && keepRunes(v, "0123456789") == v {
					p.whatsapp = v
				}
			}
			if p.number != "" {
				phones = append(phones, p)
			}
		}
	}
	return name, phones
}

func keepRunes(s, allowed string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(allowed, r) {
			return r
		}
		return -1
	}, s)
}

// contactChat is the id of the chat with a phone number: the one stored,
// which may use the person's hidden id, or a new one.
func (a *account) contactChat(ctx context.Context, phone string) string {
	pn := types.NewJID(phone, types.DefaultUserServer)
	ids := []types.JID{pn}
	if lids := a.client.Store.LIDs; lids != nil {
		if lid, err := lids.GetLIDForPN(ctx, pn); err == nil && !lid.IsEmpty() {
			ids = append(ids, lid)
		}
	}
	for _, id := range ids {
		var known bool
		if a.db.QueryRowContext(ctx, `SELECT 1 FROM wassup_chats WHERE jid = ?`, id.String()).Scan(&known) == nil {
			return id.String()
		}
	}
	return pn.String()
}

// listContacts lists the people in the address book who have a phone number,
// by name.
func (a *account) listContacts(ctx context.Context) ([]*ipc.Participant, error) {
	if a.client.Store.Contacts == nil { // Nil until the device is linked.
		return nil, errors.New("account is not connected")
	}
	all, err := a.client.Store.Contacts.GetAllContacts(ctx)
	if err != nil {
		return nil, err
	}
	var people []*ipc.Participant
	for jid, c := range all {
		// People met in groups are kept too, without a name of the address book.
		if name := orLabel(c.FullName, c.FirstName); name != "" && jid.Server == types.DefaultUserServer {
			people = append(people, &ipc.Participant{Jid: jid.String(), Name: name, AvatarPath: a.cachedAvatar(ctx, jid)})
		}
	}
	sort.Slice(people, func(i, j int) bool {
		x, y := strings.ToLower(people[i].Name), strings.ToLower(people[j].Name)
		return x < y || (x == y && people[i].Jid < people[j].Jid)
	})
	return people, nil
}

// contactsContent builds the message that shares these people.
func (a *account) contactsContent(ctx context.Context, jids []string) (*waE2E.Message, error) {
	var contacts []*waE2E.ContactMessage
	for _, id := range jids {
		jid, err := types.ParseJID(id)
		if err != nil || jid.Server != types.DefaultUserServer || jid.User == "" {
			return nil, errors.New("this contact has no phone number")
		}
		number := "+" + jid.User
		name := strings.Join(strings.Fields(orLabel(a.contactName(ctx, jid), number)), " ")
		escaped := strings.NewReplacer(`\`, `\\`, ",", `\,`, ";", `\;`).Replace(name)
		contacts = append(contacts, &waE2E.ContactMessage{DisplayName: proto.String(name), Vcard: proto.String(
			"BEGIN:VCARD\nVERSION:3.0\nN:;" + escaped + ";;;\nFN:" + escaped +
				"\nTEL;type=CELL;waid=" + jid.User + ":" + number + "\nEND:VCARD")})
	}
	switch len(contacts) {
	case 0:
		return nil, errors.New("no contacts to send")
	case 1:
		return &waE2E.Message{ContactMessage: contacts[0]}, nil
	}
	return &waE2E.Message{ContactsArrayMessage: &waE2E.ContactsArrayMessage{
		DisplayName: proto.String(fmt.Sprintf(tr("%d contacts"), len(contacts))), Contacts: contacts}}, nil
}

func (a *account) sendContacts(ctx context.Context, chat string, jids []string) (*ipc.Message, *ipc.Chat, error) {
	content, err := a.contactsContent(ctx, jids)
	if err != nil {
		return nil, nil, err
	}
	return a.send(ctx, chat, content)
}

// locationContent builds the message that shares a place; name can be empty.
func locationContent(latitude, longitude float64, name string) (*waE2E.Message, error) {
	if !validPoint(latitude, longitude) {
		return nil, errors.New("these are not coordinates")
	}
	l := &waE2E.LocationMessage{DegreesLatitude: &latitude, DegreesLongitude: &longitude}
	if name = strings.TrimSpace(name); name != "" {
		l.Name = &name
	}
	return &waE2E.Message{LocationMessage: l}, nil
}
