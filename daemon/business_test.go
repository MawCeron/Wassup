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

func TestBusinessMessageText(t *testing.T) {
	for _, c := range []struct {
		name string
		msg  *waE2E.Message
		want string
	}{
		{"buttons", &waE2E.Message{ButtonsMessage: &waE2E.ButtonsMessage{
			Header:      &waE2E.ButtonsMessage_Text{Text: "Order 123"},
			ContentText: proto.String("Your order is on its way."),
			FooterText:  proto.String("Shop"),
			Buttons:     []*waE2E.ButtonsMessage_Button{{ButtonText: &waE2E.ButtonsMessage_Button_ButtonText{DisplayText: proto.String("Track")}}},
		}}, "Order 123\nYour order is on its way.\nShop"},
		{"hydrated template", &waE2E.Message{TemplateMessage: &waE2E.TemplateMessage{
			HydratedTemplate: &waE2E.TemplateMessage_HydratedFourRowTemplate{
				HydratedContentText: proto.String("Your code is 4321."),
				HydratedFooterText:  proto.String("Do not share it."),
			},
		}}, "Your code is 4321.\nDo not share it."},
		{"four-row template", &waE2E.Message{TemplateMessage: &waE2E.TemplateMessage{
			Format: &waE2E.TemplateMessage_HydratedFourRowTemplate_{HydratedFourRowTemplate: &waE2E.TemplateMessage_HydratedFourRowTemplate{
				Title:               &waE2E.TemplateMessage_HydratedFourRowTemplate_HydratedTitleText{HydratedTitleText: "Appointment"},
				HydratedContentText: proto.String("Tomorrow at 10:00."),
			}},
		}}, "Appointment\nTomorrow at 10:00."},
		{"interactive template", &waE2E.Message{TemplateMessage: &waE2E.TemplateMessage{
			Format: &waE2E.TemplateMessage_InteractiveMessageTemplate{InteractiveMessageTemplate: &waE2E.InteractiveMessage{
				Body: &waE2E.InteractiveMessage_Body{Text: proto.String("Rate us")},
			}},
		}}, "Rate us"},
		{"list", &waE2E.Message{ListMessage: &waE2E.ListMessage{
			Title:       proto.String("Menu"),
			Description: proto.String("Pick a dish"),
			ButtonText:  proto.String("See the menu"),
		}}, "Menu\nPick a dish"},
		{"interactive", &waE2E.Message{InteractiveMessage: &waE2E.InteractiveMessage{
			Header: &waE2E.InteractiveMessage_Header{Title: proto.String("Hello")},
			Body:   &waE2E.InteractiveMessage_Body{Text: proto.String("How can we help?\n")},
			Footer: &waE2E.InteractiveMessage_Footer{Text: proto.String(" ")},
		}}, "Hello\nHow can we help?"},
		{"button reply", &waE2E.Message{ButtonsResponseMessage: &waE2E.ButtonsResponseMessage{
			Response: &waE2E.ButtonsResponseMessage_SelectedDisplayText{SelectedDisplayText: "Track"},
		}}, "Track"},
		{"template button reply", &waE2E.Message{TemplateButtonReplyMessage: &waE2E.TemplateButtonReplyMessage{SelectedDisplayText: proto.String("Yes")}}, "Yes"},
		{"list reply", &waE2E.Message{ListResponseMessage: &waE2E.ListResponseMessage{Title: proto.String("Tacos")}}, "Tacos"},
		{"interactive reply", &waE2E.Message{InteractiveResponseMessage: &waE2E.InteractiveResponseMessage{
			Body: &waE2E.InteractiveResponseMessage_Body{Text: proto.String("Sent")},
		}}, "Sent"},
		{"reaction", &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Text: proto.String("👍")}}, ""},
	} {
		if got := messageText(&events.Message{Message: c.msg}); got != c.want {
			t.Errorf("%s: text %q, want %q", c.name, got, c.want)
		}
	}
}

func TestBusinessMessagesAreSaved(t *testing.T) {
	ctx := context.Background()
	accounts, err := openAccounts(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer closeAccounts(accounts)
	a := accounts[0]

	shop := types.NewJID("5215550000000", types.DefaultUserServer)
	info := func(id string, fromMe bool) types.MessageInfo {
		return types.MessageInfo{
			MessageSource: types.MessageSource{Chat: shop, Sender: shop, IsFromMe: fromMe},
			ID:            id,
			PushName:      "Shop",
			Timestamp:     time.Unix(1_700_000_000, 0),
		}
	}
	offer := &waE2E.Message{InteractiveMessage: &waE2E.InteractiveMessage{
		Body: &waE2E.InteractiveMessage_Body{Text: proto.String("Do you want the receipt?")},
	}}
	msg, _, err := a.saveMessage(ctx, &events.Message{Info: info("B1", false), Message: offer})
	if err != nil || msg == nil || msg.Text != "Do you want the receipt?" {
		t.Fatalf("interactive message saved as %v, %v", msg, err)
	}

	// Tapping a button on the phone sends a reply that quotes the offer.
	answer := &waE2E.Message{ButtonsResponseMessage: &waE2E.ButtonsResponseMessage{
		Response: &waE2E.ButtonsResponseMessage_SelectedDisplayText{SelectedDisplayText: "Yes"},
		ContextInfo: &waE2E.ContextInfo{
			StanzaID:      proto.String("B1"),
			Participant:   proto.String(shop.String()),
			QuotedMessage: offer,
		},
	}}
	msg, _, err = a.saveMessage(ctx, &events.Message{Info: info("B2", true), Message: answer})
	if err != nil || msg == nil || msg.Text != "Yes" {
		t.Fatalf("button reply saved as %v, %v", msg, err)
	}
	if q := msg.GetQuote(); q.GetMessageId() != "B1" || q.GetText() != "Do you want the receipt?" {
		t.Fatalf("button reply quotes %v", q)
	}
}
