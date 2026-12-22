package main

import (
	"context"
	"testing"
	"time"

	"github.com/MawCeron/Wassup/daemon/ipc"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waConsumerApplication"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waVnameCert"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func templateWithPhoto() *waE2E.Message {
	return &waE2E.Message{TemplateMessage: &waE2E.TemplateMessage{
		HydratedTemplate: &waE2E.TemplateMessage_HydratedFourRowTemplate{
			Title:               &waE2E.TemplateMessage_HydratedFourRowTemplate_ImageMessage{ImageMessage: &waE2E.ImageMessage{Mimetype: proto.String("image/jpeg")}},
			HydratedContentText: proto.String("Your order is on its way"),
			HydratedFooterText:  proto.String("Example Shop"),
			HydratedButtons: []*waE2E.HydratedTemplateButton{
				{HydratedButton: &waE2E.HydratedTemplateButton_UrlButton{UrlButton: &waE2E.HydratedTemplateButton_HydratedURLButton{
					DisplayText: proto.String("Track"), URL: proto.String("https://example.org/track")}}},
				{HydratedButton: &waE2E.HydratedTemplateButton_UrlButton{UrlButton: &waE2E.HydratedTemplateButton_HydratedURLButton{
					DisplayText: proto.String("Bad"), URL: proto.String("file:///etc/passwd")}}},
				{HydratedButton: &waE2E.HydratedTemplateButton_CallButton{CallButton: &waE2E.HydratedTemplateButton_HydratedCallButton{
					DisplayText: proto.String("Call"), PhoneNumber: proto.String("+1 555 010 0000")}}},
				{Index: proto.Uint32(3), HydratedButton: &waE2E.HydratedTemplateButton_QuickReplyButton{QuickReplyButton: &waE2E.HydratedTemplateButton_HydratedQuickReplyButton{
					DisplayText: proto.String("Stop"), ID: proto.String("stop-id")}}},
			},
		},
	}}
}

func buttonsMessage() *waE2E.Message {
	return &waE2E.Message{ButtonsMessage: &waE2E.ButtonsMessage{
		Header: &waE2E.ButtonsMessage_Text{Text: "Appointment"}, ContentText: proto.String("Will you come?"),
		Buttons: []*waE2E.ButtonsMessage_Button{{ButtonID: proto.String("yes-id"),
			ButtonText: &waE2E.ButtonsMessage_Button_ButtonText{DisplayText: proto.String("Yes")}}},
	}}
}

func listMessage() *waE2E.Message {
	return &waE2E.Message{ListMessage: &waE2E.ListMessage{
		Title: proto.String("Menu"), Description: proto.String("Choose one"),
		Sections: []*waE2E.ListMessage_Section{{Rows: []*waE2E.ListMessage_Row{
			{Title: proto.String("Sales"), Description: proto.String("New orders"), RowID: proto.String("row-1")}}}},
	}}
}

func interactiveMessage() *waE2E.Message {
	button := func(name, params string) *waE2E.InteractiveMessage_NativeFlowMessage_NativeFlowButton {
		return &waE2E.InteractiveMessage_NativeFlowMessage_NativeFlowButton{Name: proto.String(name), ButtonParamsJSON: proto.String(params)}
	}
	return &waE2E.Message{InteractiveMessage: &waE2E.InteractiveMessage{
		Body: &waE2E.InteractiveMessage_Body{Text: proto.String("Your code")},
		InteractiveMessage: &waE2E.InteractiveMessage_NativeFlowMessage_{NativeFlowMessage: &waE2E.InteractiveMessage_NativeFlowMessage{
			Buttons: []*waE2E.InteractiveMessage_NativeFlowMessage_NativeFlowButton{
				button("cta_copy", `{"display_text":"Copy code","copy_code":"123456"}`),
				button("quick_reply", `{"display_text":"Help","id":"help-id"}`),
				button("single_select", `{"title":"More","sections":[{"rows":[{"id":"r1","title":"Hours","description":"Opening hours"}]}]}`),
				button("quick_reply", `not json`),
			}}},
	}}
}

// saveBusiness stores a message as one from a business and returns it as read back.
func saveBusiness(t *testing.T, a *account, id string, m *waE2E.Message) *ipc.Message {
	t.Helper()
	ctx := context.Background()
	chat := types.NewJID("15550100200", types.DefaultUserServer)
	saved, _, err := a.saveMessage(ctx, &events.Message{Message: m, Info: types.MessageInfo{
		MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: id, PushName: "Example Shop",
		Timestamp: time.Unix(1_700_000_000, 0),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if saved == nil {
		t.Fatalf("%s: not stored", id)
	}
	read, err := a.message(ctx, chat.String(), id)
	if err != nil || read == nil {
		t.Fatalf("%s: not read back: %v", id, err)
	}
	if len(saved.Options) != len(read.Options) {
		t.Fatalf("%s: %d options when received, %d when read", id, len(saved.Options), len(read.Options))
	}
	return read
}

func testAccount(t *testing.T) *account {
	t.Helper()
	accounts, err := openAccounts(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeAccounts(accounts) })
	return accounts[0]
}

func TestBusinessMessagesAreStored(t *testing.T) {
	a := testAccount(t)

	m := saveBusiness(t, a, "template", templateWithPhoto())
	if m.Text != "Your order is on its way\nExample Shop" || m.Media.GetKind() != ipc.MediaKind_MEDIA_KIND_IMAGE {
		t.Fatalf("template: %q %v", m.Text, m.Media)
	}
	// The link that is not a web address is left out.
	if len(m.Options) != 3 || m.Options[0].Url != "https://example.org/track" ||
		m.Options[1].Phone != "+15550100000" || m.Options[2].Label != "Stop" {
		t.Fatalf("template options: %v", m.Options)
	}

	if m = saveBusiness(t, a, "buttons", buttonsMessage()); m.Text != "Appointment\nWill you come?" ||
		len(m.Options) != 1 || m.Options[0].Label != "Yes" {
		t.Fatalf("buttons: %q %v", m.Text, m.Options)
	}
	if m = saveBusiness(t, a, "list", listMessage()); m.Text != "Menu\nChoose one" ||
		len(m.Options) != 1 || m.Options[0].Description != "New orders" {
		t.Fatalf("list: %q %v", m.Text, m.Options)
	}
	if m = saveBusiness(t, a, "interactive", interactiveMessage()); m.Text != "Your code" ||
		len(m.Options) != 3 || m.Options[0].Code != "123456" || m.Options[1].Label != "Help" || m.Options[2].Label != "Hours" {
		t.Fatalf("interactive: %q %v", m.Text, m.Options)
	}
	// What only the daemon needs does not reach the UI.
	for _, o := range m.Options {
		if o.Id != "" || o.Reply != ipc.OptionReply_OPTION_REPLY_UNSPECIFIED {
			t.Fatalf("internal fields sent: %v", o)
		}
	}
	hidden := &waE2E.Message{PlaceholderMessage: &waE2E.PlaceholderMessage{}}
	if m = saveBusiness(t, a, "hidden", hidden); m.Text != phoneOnlyPlaceholder() {
		t.Fatalf("hidden: %q", m.Text)
	}
}

func TestBusinessNameWithoutPushName(t *testing.T) {
	info := types.MessageInfo{VerifiedName: &types.VerifiedName{
		Details: &waVnameCert.VerifiedNameCertificate_Details{VerifiedName: proto.String("Example Shop")}}}
	if got := ownName(info); got != "Example Shop" {
		t.Fatalf("got %q", got)
	}
	if info.PushName = "Shop"; ownName(info) != "Shop" || ownName(types.MessageInfo{}) != "" {
		t.Fatal("the chosen name goes first, and none is no name")
	}
}

func TestOptionReplies(t *testing.T) {
	a := testAccount(t)
	ctx := context.Background()
	chat := "15550100200@s.whatsapp.net"
	reply := func(id string, m *waE2E.Message, n uint32) *waE2E.Message {
		t.Helper()
		saveBusiness(t, a, id, m)
		content, err := a.optionReply(ctx, chat, id, n)
		if err != nil {
			t.Fatal(err)
		}
		// The reply is shown as the option's text, quoting the message.
		shown, _ := ordinary(content)
		if q := quoteOf(shown); q.GetMessageId() != id {
			t.Fatalf("%s: quotes %q", id, q.GetMessageId())
		}
		return content
	}

	if r := reply("b", buttonsMessage(), 0).GetButtonsResponseMessage(); r.GetSelectedButtonID() != "yes-id" || r.GetSelectedDisplayText() != "Yes" {
		t.Fatalf("buttons: %v", r)
	}
	if r := reply("l", listMessage(), 0).GetListResponseMessage(); r.GetSingleSelectReply().GetSelectedRowID() != "row-1" || r.GetTitle() != "Sales" {
		t.Fatalf("list: %v", r)
	}
	if r := reply("t", templateWithPhoto(), 2).GetTemplateButtonReplyMessage(); r.GetSelectedID() != "stop-id" || r.GetSelectedIndex() != 3 {
		t.Fatalf("template: %v", r)
	}
	if r := reply("i", interactiveMessage(), 1).GetExtendedTextMessage(); r.GetText() != "Help" {
		t.Fatalf("interactive: %v", r)
	}
	for _, n := range []uint32{0, 99} { // A link, and one that does not exist.
		if _, err := a.optionReply(ctx, chat, "t", n); err == nil {
			t.Fatalf("option %d of the template can be answered with", n)
		}
	}
}

func TestDeletedBusinessMessageLosesItsOptions(t *testing.T) {
	a := testAccount(t)
	saveBusiness(t, a, "b", buttonsMessage())
	chat := "15550100200@s.whatsapp.net"
	if err := a.markDeleted(context.Background(), chat, "b"); err != nil {
		t.Fatal(err)
	}
	if m, err := a.message(context.Background(), chat, "b"); err != nil || len(m.Options) != 0 {
		t.Fatalf("options left: %v %v", m, err)
	}
}

func TestNewerTransport(t *testing.T) {
	content := func(c *waConsumerApplication.ConsumerApplication_Content) *events.FBMessage {
		return &events.FBMessage{Message: &waConsumerApplication.ConsumerApplication{Payload: &waConsumerApplication.ConsumerApplication_Payload{
			Payload: &waConsumerApplication.ConsumerApplication_Payload_Content{Content: c}}}}
	}
	text := content(&waConsumerApplication.ConsumerApplication_Content{Content: &waConsumerApplication.ConsumerApplication_Content_MessageText{
		MessageText: &waCommon.MessageText{Text: proto.String("Hello")}}})
	if got := messageText(fromNewerTransport(text)); got != "Hello" {
		t.Fatalf("text: %q", got)
	}
	photo := content(&waConsumerApplication.ConsumerApplication_Content{Content: &waConsumerApplication.ConsumerApplication_Content_ImageMessage{
		ImageMessage: &waConsumerApplication.ConsumerApplication_ImageMessage{}}})
	if got := messageText(fromNewerTransport(photo)); got != "["+tr("Photo")+"]" {
		t.Fatalf("photo: %q", got)
	}
	reaction := content(&waConsumerApplication.ConsumerApplication_Content{Content: &waConsumerApplication.ConsumerApplication_Content_ReactionMessage{
		ReactionMessage: &waConsumerApplication.ConsumerApplication_ReactionMessage{}}})
	if fromNewerTransport(reaction) != nil {
		t.Fatal("a reaction became a message")
	}
}

func TestUnknownKindsNamesOnlyWhatIsLost(t *testing.T) {
	m := &waE2E.Message{OrderMessage: &waE2E.OrderMessage{Message: proto.String("private")},
		MessageContextInfo: &waE2E.MessageContextInfo{}}
	if got := unknownKinds(m); len(got) != 1 || got[0] != "orderMessage" {
		t.Fatalf("got %v", got)
	}
	if got := unknownKinds(&waE2E.Message{PollUpdateMessage: &waE2E.PollUpdateMessage{}}); len(got) != 0 {
		t.Fatalf("a vote is not a lost message: %v", got)
	}
}
