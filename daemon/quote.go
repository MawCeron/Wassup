package main

import (
	"context"

	"github.com/MawCeron/Wassup/daemon/ipc"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// maxQuoteRunes keeps stored quotes short; the UI shows two lines at most.
const maxQuoteRunes = 200

// contextsOf lists the context of whichever parts a message has; most
// messages have one part, so at most one is non-nil.
func contextsOf(m *waE2E.Message) []*waE2E.ContextInfo {
	return []*waE2E.ContextInfo{
		m.GetExtendedTextMessage().GetContextInfo(),
		m.GetImageMessage().GetContextInfo(),
		m.GetVideoMessage().GetContextInfo(),
		m.GetAudioMessage().GetContextInfo(),
		m.GetDocumentMessage().GetContextInfo(),
		m.GetStickerMessage().GetContextInfo(),
		m.GetContactMessage().GetContextInfo(),
		m.GetContactsArrayMessage().GetContextInfo(),
		m.GetLocationMessage().GetContextInfo(),
		m.GetPollCreationMessage().GetContextInfo(),
	}
}

// contextOf is the reply information of whichever part a message has.
func contextOf(m *waE2E.Message) *waE2E.ContextInfo {
	for _, c := range contextsOf(m) {
		if c.GetStanzaID() != "" {
			return c
		}
	}
	return nil
}

// quoteOf returns what a reply quotes, without the sender's name, which is
// looked up when read, or nil for messages that are not replies.
func quoteOf(m *waE2E.Message) *ipc.Quote {
	c := contextOf(m)
	if c == nil {
		return nil
	}
	quoted, _ := ordinary(c.GetQuotedMessage())
	kind, voice := quotedKind(quoted)
	full := quotedText(quoted)
	if kind != ipc.MediaKind_MEDIA_KIND_UNSPECIFIED && full == mediaLabel(kind, voice) {
		full = "" // Only the label: it is written when shown, in the language then.
	}
	text := []rune(full)
	if len(text) > maxQuoteRunes {
		text = append(text[:maxQuoteRunes-1], '…')
	}
	return &ipc.Quote{
		MessageId: c.GetStanzaID(), SenderJid: c.GetParticipant(), Text: string(text),
		Thumbnail: quotedThumbnail(quoted), Kind: kind, VoiceNote: voice,
	}
}

// quotedKind says what kind of attachment a quoted message had, and whether
// it was a voice note.
func quotedKind(m *waE2E.Message) (ipc.MediaKind, bool) {
	switch {
	case m.GetImageMessage() != nil:
		return ipc.MediaKind_MEDIA_KIND_IMAGE, false
	case m.GetVideoMessage() != nil:
		return ipc.MediaKind_MEDIA_KIND_VIDEO, false
	case m.GetStickerMessage() != nil:
		return ipc.MediaKind_MEDIA_KIND_STICKER, false
	case m.GetAudioMessage() != nil:
		return ipc.MediaKind_MEDIA_KIND_AUDIO, m.GetAudioMessage().GetPTT()
	case m.GetDocumentMessage() != nil:
		return ipc.MediaKind_MEDIA_KIND_DOCUMENT, false
	}
	return ipc.MediaKind_MEDIA_KIND_UNSPECIFIED, false
}

// mediaLabel names a kind of attachment, in the current language.
func mediaLabel(kind ipc.MediaKind, voice bool) string {
	switch {
	case voice:
		return tr("Voice message")
	case kind == ipc.MediaKind_MEDIA_KIND_IMAGE:
		return tr("Photo")
	case kind == ipc.MediaKind_MEDIA_KIND_VIDEO:
		return tr("Video")
	case kind == ipc.MediaKind_MEDIA_KIND_STICKER:
		return tr("Sticker")
	case kind == ipc.MediaKind_MEDIA_KIND_AUDIO:
		return tr("Audio")
	case kind == ipc.MediaKind_MEDIA_KIND_DOCUMENT:
		return tr("Document")
	}
	return ""
}

// legacyKind recognizes quotes stored before they had a kind, whose text is
// the label of an attachment, in English or in the language of the time.
func legacyKind(text string) (kind ipc.MediaKind, voice, ok bool) {
	for _, c := range []struct {
		english string
		kind    ipc.MediaKind
		voice   bool
	}{
		{"Photo", ipc.MediaKind_MEDIA_KIND_IMAGE, false},
		{"Video", ipc.MediaKind_MEDIA_KIND_VIDEO, false},
		{"Sticker", ipc.MediaKind_MEDIA_KIND_STICKER, false},
		{"Voice message", ipc.MediaKind_MEDIA_KIND_AUDIO, true},
		{"Audio", ipc.MediaKind_MEDIA_KIND_AUDIO, false},
		{"Document", ipc.MediaKind_MEDIA_KIND_DOCUMENT, false},
	} {
		if text == c.english || text == tr(c.english) {
			return c.kind, c.voice, true
		}
	}
	return 0, false, false
}

// quotedThumbnail is the small image a quoted photo, video, sticker or
// document carries, if any.
func quotedThumbnail(m *waE2E.Message) []byte {
	for _, thumb := range [][]byte{
		m.GetImageMessage().GetJPEGThumbnail(),
		m.GetVideoMessage().GetJPEGThumbnail(),
		m.GetStickerMessage().GetPngThumbnail(),
		m.GetDocumentMessage().GetJPEGThumbnail(),
	} {
		if len(thumb) > 0 {
			return thumb
		}
	}
	return nil
}

// showQuoteThumbnail caches a quote's image and swaps its bytes for the
// file's path, which is what the UI gets.
func (a *account) showQuoteThumbnail(q *ipc.Quote) {
	q.ThumbnailPath = a.cacheThumbnail(q.Thumbnail)
	q.Thumbnail = nil
}

// quotedText is a quoted message's text or caption, or what kind of
// message it was.
func quotedText(m *waE2E.Message) string {
	if t := m.GetConversation(); t != "" {
		return t
	}
	if t := m.GetExtendedTextMessage().GetText(); t != "" {
		return t
	}
	switch {
	case m.GetImageMessage() != nil:
		return orLabel(m.GetImageMessage().GetCaption(), tr("Photo"))
	case m.GetVideoMessage() != nil:
		return orLabel(m.GetVideoMessage().GetCaption(), tr("Video"))
	case m.GetStickerMessage() != nil:
		return tr("Sticker")
	case m.GetAudioMessage() != nil:
		if m.GetAudioMessage().GetPTT() {
			return tr("Voice message")
		}
		return tr("Audio")
	case m.GetDocumentMessage() != nil:
		d := m.GetDocumentMessage()
		return orLabel(d.GetCaption(), orLabel(d.GetFileName(), tr("Document")))
	case m.GetContactMessage() != nil, m.GetContactsArrayMessage() != nil:
		return orLabel(sharedText(m), tr("Contact"))
	case m.GetLocationMessage() != nil:
		return orLabel(sharedText(m), tr("Location"))
	case pollOf(m) != nil:
		return orLabel(pollOf(m).GetName(), tr("Poll"))
	}
	return tr("Message")
}

func orLabel(text, label string) string {
	if text != "" {
		return text
	}
	return label
}

// quoteFromBlob reads a stored quote and fills in who wrote it.
func (a *account) quoteFromBlob(ctx context.Context, blob []byte) *ipc.Quote {
	if blob == nil {
		return nil
	}
	var q ipc.Quote
	if proto.Unmarshal(blob, &q) != nil {
		return nil
	}
	if q.Kind == ipc.MediaKind_MEDIA_KIND_UNSPECIFIED {
		if kind, voice, ok := legacyKind(q.Text); ok {
			q.Kind, q.VoiceNote, q.Text = kind, voice, ""
		}
	}
	a.nameQuote(ctx, &q)
	a.showQuoteThumbnail(&q)
	return &q
}

func (a *account) nameQuote(ctx context.Context, q *ipc.Quote) {
	q.Text = a.namedMentions(ctx, q.Text, "")
	sender, err := types.ParseJID(q.SenderJid)
	if err != nil {
		return
	}
	store := a.client.Store
	own := func(j *types.JID) bool { return j != nil && !j.IsEmpty() && j.User == sender.User }
	if own(store.ID) || own(&store.LID) {
		q.FromMe = true
		return
	}
	q.SenderName = a.contactName(ctx, sender)
}
