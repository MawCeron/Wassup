package main

import (
	"strings"

	"go.mau.fi/whatsmeow/proto/waE2E"
)

// businessText returns the text of the kinds of message businesses send,
// with buttons, lists, templates or interactive parts, and of the replies
// made by tapping them, or "" for any other message. A title and a footer
// go on lines of their own around the body; the buttons are not shown.
func businessText(m *waE2E.Message) string {
	switch {
	case m.GetButtonsMessage() != nil:
		b := m.GetButtonsMessage()
		return joinLines(b.GetText(), b.GetContentText(), b.GetFooterText())
	case m.GetTemplateMessage() != nil:
		t := m.GetTemplateMessage()
		if h := t.GetHydratedTemplate(); h != nil {
			return joinLines(h.GetHydratedTitleText(), h.GetHydratedContentText(), h.GetHydratedFooterText())
		}
		if h := t.GetHydratedFourRowTemplate(); h != nil {
			return joinLines(h.GetHydratedTitleText(), h.GetHydratedContentText(), h.GetHydratedFooterText())
		}
		return interactiveText(t.GetInteractiveMessageTemplate())
	case m.GetListMessage() != nil:
		l := m.GetListMessage()
		return joinLines(l.GetTitle(), l.GetDescription(), l.GetFooterText())
	case m.GetInteractiveMessage() != nil:
		return interactiveText(m.GetInteractiveMessage())
	case m.GetButtonsResponseMessage() != nil:
		return m.GetButtonsResponseMessage().GetSelectedDisplayText()
	case m.GetTemplateButtonReplyMessage() != nil:
		return m.GetTemplateButtonReplyMessage().GetSelectedDisplayText()
	case m.GetListResponseMessage() != nil:
		return m.GetListResponseMessage().GetTitle()
	case m.GetInteractiveResponseMessage() != nil:
		return m.GetInteractiveResponseMessage().GetBody().GetText()
	}
	return ""
}

func interactiveText(m *waE2E.InteractiveMessage) string {
	return joinLines(m.GetHeader().GetTitle(), m.GetBody().GetText(), m.GetFooter().GetText())
}

// joinLines puts the parts that are not empty on lines of their own.
func joinLines(parts ...string) string {
	var kept []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, "\n")
}

// businessContexts lists the context of the business parts a message may
// have, so that a reply made by tapping a button quotes the message.
func businessContexts(m *waE2E.Message) []*waE2E.ContextInfo {
	return []*waE2E.ContextInfo{
		m.GetButtonsMessage().GetContextInfo(),
		m.GetTemplateMessage().GetContextInfo(),
		m.GetListMessage().GetContextInfo(),
		m.GetInteractiveMessage().GetContextInfo(),
		m.GetButtonsResponseMessage().GetContextInfo(),
		m.GetTemplateButtonReplyMessage().GetContextInfo(),
		m.GetListResponseMessage().GetContextInfo(),
		m.GetInteractiveResponseMessage().GetContextInfo(),
	}
}
