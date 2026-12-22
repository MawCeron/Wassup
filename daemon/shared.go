package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/MawCeron/Wassup/daemon/ipc"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// sharedOf returns the contacts or the location of a message, as a message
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

// sharedText is what a shared message says: the names of its contacts, or the
// name and address of its place. It is empty when there are none.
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
	default:
		return ""
	}
	return strings.TrimSpace(label + " " + strings.ReplaceAll(sharedText(m), "\n", ", "))
}

// showShared fills in what the UI shows of a shared message: a text when it
// has none, and what can be done with it.
func (a *account) showShared(ctx context.Context, msg *ipc.Message, m *waE2E.Message) {
	if l := m.GetLocationMessage(); l != nil {
		if msg.Text == "" {
			msg.Text = tr("Location")
		}
		if l.GetIsLive() {
			msg.Text += "\n" + tr("Live location: follow it on your phone")
		}
		if l.DegreesLatitude != nil && l.DegreesLongitude != nil && validPoint(l.GetDegreesLatitude(), l.GetDegreesLongitude()) {
			// Made from the point: the address in the message can be any.
			msg.Options = []*ipc.Option{{Label: tr("Open map"), PicturePath: a.cacheThumbnail(l.GetJPEGThumbnail()),
				Url: fmt.Sprintf("https://www.openstreetmap.org/?mlat=%[1]f&mlon=%[2]f#map=17/%[1]f/%[2]f", l.GetDegreesLatitude(), l.GetDegreesLongitude())}}
		}
		return
	}
	contacts := contactsIn(m)
	if msg.Text == "" {
		msg.Text = tr("Contact")
	}
	for _, c := range contacts {
		_, phones := readCard(c.GetVcard())
		for _, p := range phones {
			whose := p.number
			if name := cardName(c); len(contacts) > 1 && name != "" {
				whose = name + " · " + p.number
			}
			if p.whatsapp != "" {
				msg.Options = append(msg.Options, &ipc.Option{Label: tr("Send message"), Description: whose, ChatJid: a.contactChat(ctx, p.whatsapp)})
			}
			msg.Options = append(msg.Options, &ipc.Option{Label: tr("Copy number"), Code: p.number})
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
