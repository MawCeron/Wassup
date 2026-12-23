package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/MawCeron/Wassup/daemon/ipc"
	armadillo "go.mau.fi/whatsmeow/proto"
	"go.mau.fi/whatsmeow/proto/waConsumerApplication"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// ownName is the name a sender gives itself: the one they chose or, for a
// business that sends none, the one WhatsApp verified.
func ownName(info types.MessageInfo) string {
	if info.PushName == "" && info.VerifiedName != nil {
		return info.VerifiedName.Details.GetVerifiedName()
	}
	return info.PushName
}

// phoneOnlyPlaceholder stands for a message whose content only the phone gets.
func phoneOnlyPlaceholder() string { return tr("[Message] Open it on your phone") }

// header is the part above the text of a business's message, which each kind
// of message declares by itself.
type header interface {
	GetImageMessage() *waE2E.ImageMessage
	GetVideoMessage() *waE2E.VideoMessage
	GetDocumentMessage() *waE2E.DocumentMessage
}

// ordinary turns a message only businesses send, or the answer to one, into
// the text, photo, video or document it looks like, with the options it
// offers, a live location into a location, and any poll into the first form of polls. Any other message is returned as it is.
func ordinary(m *waE2E.Message) (*waE2E.Message, []*ipc.Option) {
	switch {
	case m.GetAudioStickerMessage().GetMessage() != nil:
		return m.GetAudioStickerMessage().GetMessage(), nil // Only in a quote, which comes wrapped.
	case m.GetLiveLocationMessage() != nil:
		return liveLocation(m.GetLiveLocationMessage()), nil
	case m.GetPollCreationMessage() == nil && pollOf(m) != nil:
		return &waE2E.Message{PollCreationMessage: pollOf(m)}, nil
	case m.GetTemplateMessage() != nil:
		return fromTemplate(m.GetTemplateMessage())
	case m.GetHighlyStructuredMessage().GetHydratedHsm() != nil:
		return fromTemplate(m.GetHighlyStructuredMessage().GetHydratedHsm())
	case m.GetInteractiveMessage() != nil:
		return fromInteractive(m.GetInteractiveMessage(), nil)
	case m.GetButtonsMessage() != nil:
		b := m.GetButtonsMessage()
		var options []*ipc.Option
		for _, button := range b.GetButtons() {
			if flow := button.GetNativeFlowInfo(); flow != nil {
				options = append(options, flowOptions(flow.GetName(), flow.GetParamsJSON())...)
			} else {
				options = append(options, &ipc.Option{Label: button.GetButtonText().GetDisplayText(),
					Reply: ipc.OptionReply_OPTION_REPLY_BUTTON, Id: button.GetButtonID()})
			}
		}
		return compose(b, b.GetContextInfo(), b.GetText(), b.GetContentText(), b.GetFooterText()), usable(options)
	case m.GetListMessage() != nil:
		l := m.GetListMessage()
		var options []*ipc.Option
		for _, section := range l.GetSections() {
			for _, row := range section.GetRows() {
				options = append(options, &ipc.Option{Label: row.GetTitle(), Description: row.GetDescription(),
					Reply: ipc.OptionReply_OPTION_REPLY_LIST, Id: row.GetRowID()})
			}
		}
		return compose(nil, l.GetContextInfo(), l.GetTitle(), l.GetDescription(), l.GetFooterText()), usable(options)
	case m.GetPlaceholderMessage() != nil:
		return &waE2E.Message{Conversation: proto.String(phoneOnlyPlaceholder())}, nil
	case m.GetButtonsResponseMessage() != nil:
		r := m.GetButtonsResponseMessage()
		return compose(nil, r.GetContextInfo(), r.GetSelectedDisplayText()), nil
	case m.GetListResponseMessage() != nil:
		r := m.GetListResponseMessage()
		return compose(nil, r.GetContextInfo(), r.GetTitle()), nil
	case m.GetTemplateButtonReplyMessage() != nil:
		r := m.GetTemplateButtonReplyMessage()
		return compose(nil, r.GetContextInfo(), r.GetSelectedDisplayText()), nil
	case m.GetInteractiveResponseMessage() != nil:
		r := m.GetInteractiveResponseMessage()
		return compose(nil, r.GetContextInfo(), r.GetBody().GetText()), nil
	}
	return m, nil
}

func fromTemplate(t *waE2E.TemplateMessage) (*waE2E.Message, []*ipc.Option) {
	if i := t.GetInteractiveMessageTemplate(); i != nil {
		return fromInteractive(i, t.GetContextInfo())
	}
	content := t.GetHydratedTemplate()
	if content == nil {
		content = t.GetHydratedFourRowTemplate()
	}
	var options []*ipc.Option
	for _, b := range content.GetHydratedButtons() {
		switch {
		case b.GetUrlButton() != nil:
			options = append(options, link(b.GetUrlButton().GetDisplayText(), b.GetUrlButton().GetURL()))
		case b.GetCallButton() != nil:
			options = append(options, call(b.GetCallButton().GetDisplayText(), b.GetCallButton().GetPhoneNumber()))
		case b.GetQuickReplyButton() != nil:
			options = append(options, &ipc.Option{Label: b.GetQuickReplyButton().GetDisplayText(),
				Reply: ipc.OptionReply_OPTION_REPLY_TEMPLATE, Id: b.GetQuickReplyButton().GetID(), Index: b.GetIndex()})
		}
	}
	return compose(content, t.GetContextInfo(),
		content.GetHydratedTitleText(), content.GetHydratedContentText(), content.GetHydratedFooterText()), usable(options)
}

func fromInteractive(i *waE2E.InteractiveMessage, context *waE2E.ContextInfo) (*waE2E.Message, []*ipc.Option) {
	if i.GetContextInfo() != nil {
		context = i.GetContextInfo()
	}
	lines := []string{i.GetHeader().GetTitle(), i.GetHeader().GetSubtitle(), i.GetBody().GetText()}
	var options []*ipc.Option
	add := func(part *waE2E.InteractiveMessage) {
		for _, b := range part.GetNativeFlowMessage().GetButtons() {
			options = append(options, flowOptions(b.GetName(), b.GetButtonParamsJSON())...)
		}
	}
	add(i)
	// The cards of a carousel, one after another, without their pictures.
	for _, card := range i.GetCarouselMessage().GetCards() {
		lines = append(lines, card.GetHeader().GetTitle(), card.GetBody().GetText())
		add(card)
	}
	return compose(i.GetHeader(), context, append(lines, i.GetFooter().GetText())...), usable(options)
}

// compose builds an ordinary message from the parts of a business's.
func compose(h header, context *waE2E.ContextInfo, lines ...string) *waE2E.Message {
	text := strings.Join(slices.DeleteFunc(lines, func(l string) bool { return strings.TrimSpace(l) == "" }), "\n")
	if h != nil {
		switch {
		case h.GetImageMessage() != nil:
			image := proto.Clone(h.GetImageMessage()).(*waE2E.ImageMessage)
			image.Caption, image.ContextInfo = &text, context
			return &waE2E.Message{ImageMessage: image}
		case h.GetVideoMessage() != nil:
			video := proto.Clone(h.GetVideoMessage()).(*waE2E.VideoMessage)
			video.Caption, video.ContextInfo = &text, context
			return &waE2E.Message{VideoMessage: video}
		case h.GetDocumentMessage() != nil:
			document := proto.Clone(h.GetDocumentMessage()).(*waE2E.DocumentMessage)
			document.Caption, document.ContextInfo = &text, context
			return &waE2E.Message{DocumentMessage: document}
		}
	}
	return &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: &text, ContextInfo: context}}
}

func link(label, address string) *ipc.Option {
	// The business writes the address, and the desktop would open any kind.
	if u, err := url.Parse(address); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil
	}
	return &ipc.Option{Label: label, Url: address}
}

func call(label, number string) *ipc.Option {
	digits := keepRunes(number, "0123456789")
	if digits == "" {
		return nil
	}
	return &ipc.Option{Label: label, Phone: "+" + digits}
}

// flowOptions reads a button of an interactive message, whose content is
// JSON. Kinds that need WhatsApp's own screens, such as payments, are left out.
func flowOptions(name, params string) []*ipc.Option {
	type row struct{ Title, Description string }
	var p struct {
		DisplayText string `json:"display_text"`
		URL         string
		PhoneNumber string `json:"phone_number"`
		CopyCode    string `json:"copy_code"`
		Sections    []struct{ Rows []row }
	}
	if json.Unmarshal([]byte(params), &p) != nil {
		return nil
	}
	switch name {
	case "cta_url":
		return []*ipc.Option{link(p.DisplayText, p.URL)}
	case "cta_call":
		return []*ipc.Option{call(p.DisplayText, p.PhoneNumber)}
	case "cta_copy":
		if p.CopyCode == "" {
			return nil
		}
		return []*ipc.Option{{Label: p.DisplayText, Code: p.CopyCode}}
	case "quick_reply":
		return []*ipc.Option{{Label: p.DisplayText, Reply: ipc.OptionReply_OPTION_REPLY_TEXT}}
	case "single_select":
		var options []*ipc.Option
		for _, section := range p.Sections {
			for _, r := range section.Rows {
				options = append(options, &ipc.Option{Label: r.Title, Description: r.Description,
					Reply: ipc.OptionReply_OPTION_REPLY_TEXT})
			}
		}
		return options
	}
	return nil
}

// usable leaves out the options with nothing to show or to do.
func usable(options []*ipc.Option) []*ipc.Option {
	return slices.DeleteFunc(options, func(o *ipc.Option) bool { return o == nil || o.Label == "" })
}

// shownOptions are a message's options as the UI gets them; blob is the
// options column.
func shownOptions(blob []byte) []*ipc.Option {
	var list ipc.Message
	if proto.Unmarshal(blob, &list) != nil {
		return nil
	}
	for _, o := range list.Options {
		o.Reply, o.Id, o.Index = ipc.OptionReply_OPTION_REPLY_UNSPECIFIED, "", 0
	}
	return list.Options
}

// optionReply builds the answer to a business's message with its option n.
func (a *account) optionReply(ctx context.Context, chat, id string, n uint32) (*waE2E.Message, error) {
	var blob []byte
	err := a.db.QueryRowContext(ctx, `SELECT options FROM wassup_messages WHERE chat_jid = ? AND id = ?`, chat, id).Scan(&blob)
	if err != nil {
		return nil, fmt.Errorf("message to answer: %w", err)
	}
	var list ipc.Message
	if err := proto.Unmarshal(blob, &list); err != nil {
		return nil, err
	}
	if int(n) >= len(list.Options) {
		return nil, errors.New("unknown option")
	}
	reply, err := a.replyContext(ctx, chat, id)
	if err != nil {
		return nil, err
	}
	o := list.Options[n]
	switch o.Reply {
	case ipc.OptionReply_OPTION_REPLY_BUTTON:
		return &waE2E.Message{ButtonsResponseMessage: &waE2E.ButtonsResponseMessage{
			Response:         &waE2E.ButtonsResponseMessage_SelectedDisplayText{SelectedDisplayText: o.Label},
			SelectedButtonID: &o.Id, Type: waE2E.ButtonsResponseMessage_DISPLAY_TEXT.Enum(), ContextInfo: reply}}, nil
	case ipc.OptionReply_OPTION_REPLY_LIST:
		return &waE2E.Message{ListResponseMessage: &waE2E.ListResponseMessage{
			Title: &o.Label, Description: &o.Description, ListType: waE2E.ListResponseMessage_SINGLE_SELECT.Enum(),
			SingleSelectReply: &waE2E.ListResponseMessage_SingleSelectReply{SelectedRowID: &o.Id}, ContextInfo: reply}}, nil
	case ipc.OptionReply_OPTION_REPLY_TEMPLATE:
		return &waE2E.Message{TemplateButtonReplyMessage: &waE2E.TemplateButtonReplyMessage{
			SelectedID: &o.Id, SelectedDisplayText: &o.Label, SelectedIndex: &o.Index, ContextInfo: reply}}, nil
	case ipc.OptionReply_OPTION_REPLY_TEXT:
		// The phone answers interactive messages in a form of their own, which
		// no source we found documents, so the label goes as an ordinary reply.
		return &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: &o.Label, ContextInfo: reply}}, nil
	}
	return nil, errors.New("this option is not an answer")
}

// chooseOption answers a business with an option of its message.
func (a *account) chooseOption(ctx context.Context, chat, id string, n uint32) (*ipc.Message, *ipc.Chat, error) {
	content, err := a.optionReply(ctx, chat, id, n)
	if err != nil {
		return nil, nil, err
	}
	return a.send(ctx, chat, content)
}

// fromNewerTransport turns a message in the format WhatsApp shares with
// Messenger into an ordinary one, or nil when there is nothing to show. Its
// files are only named: they download in another way.
func fromNewerTransport(e *events.FBMessage) *events.Message {
	show := func(text string) *events.Message {
		return &events.Message{Info: e.Info, Message: &waE2E.Message{Conversation: &text}}
	}
	if _, ok := e.Message.(*armadillo.Unsupported_BusinessApplication); ok {
		return show(phoneOnlyPlaceholder())
	}
	file := func(kind ipc.MediaKind, voice bool, caption string) *events.Message {
		return show(orLabel(caption, "["+mediaLabel(kind, voice)+"]"))
	}
	switch c := e.GetConsumerApplication().GetPayload().GetContent().GetContent().(type) {
	case *waConsumerApplication.ConsumerApplication_Content_MessageText:
		return show(c.MessageText.GetText())
	case *waConsumerApplication.ConsumerApplication_Content_ExtendedTextMessage:
		return show(c.ExtendedTextMessage.GetText().GetText())
	case *waConsumerApplication.ConsumerApplication_Content_ImageMessage:
		return file(ipc.MediaKind_MEDIA_KIND_IMAGE, false, c.ImageMessage.GetCaption().GetText())
	case *waConsumerApplication.ConsumerApplication_Content_VideoMessage:
		return file(ipc.MediaKind_MEDIA_KIND_VIDEO, false, c.VideoMessage.GetCaption().GetText())
	case *waConsumerApplication.ConsumerApplication_Content_DocumentMessage:
		return file(ipc.MediaKind_MEDIA_KIND_DOCUMENT, false, c.DocumentMessage.GetFileName())
	case *waConsumerApplication.ConsumerApplication_Content_AudioMessage:
		return file(ipc.MediaKind_MEDIA_KIND_AUDIO, c.AudioMessage.GetPTT(), "")
	case *waConsumerApplication.ConsumerApplication_Content_StickerMessage:
		return file(ipc.MediaKind_MEDIA_KIND_STICKER, false, "")
	}
	return nil
}

// silentKinds are the parts of a message that are not something to read.
var silentKinds = []string{
	"senderKeyDistributionMessage", "fastRatchetKeySenderKeyDistributionMessage", "messageContextInfo",
	"protocolMessage", "reactionMessage", "encReactionMessage", "pollUpdateMessage", "keepInChatMessage",
	"pinInChatMessage", "groupRootKeyShare", "rootSecretDistributeMessage", "stickerSyncRmrMessage",
	"messageHistoryBundle", "messageHistoryNotice", "secretEncryptedMessage", "albumMessage",
}

// unknownKinds names the parts of a message that Wassup does not show, for
// the log. It never includes their content.
func unknownKinds(m *waE2E.Message) []string {
	var kinds []string
	m.ProtoReflect().Range(func(f protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		if name := string(f.Name()); !slices.Contains(silentKinds, name) {
			kinds = append(kinds, name)
		}
		return true
	})
	return kinds
}
