package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"github.com/MawCeron/Wassup/daemon/ipc"
)

func TestMentionNamesReplaceOnlyKnownMentions(t *testing.T) {
	mentions := []*ipc.Mention{{Token: "5215551111111", Name: "Ana"}, {Token: "98765432109876", Name: "Luis"}}
	for text, want := range map[string]string{
		"hola @5215551111111":                      "hola @Ana",
		"@5215551111111, y @98765432109876!":       "@Ana, y @Luis!",
		"@5215559999999 no se conoce":              "@5215559999999 no se conoce",
		"correo a@5215551111111.com no es mención": "correo a@5215551111111.com no es mención",
		"@123 es corto":                            "@123 es corto",
		"sin menciones":                            "sin menciones",
	} {
		if got := withMentionNames(text, mentions); got != want {
			t.Errorf("withMentionNames(%q) = %q, want %q", text, got, want)
		}
	}
	if got := withMentionNames("@5215551111111", nil); got != "@5215551111111" {
		t.Errorf("without mentions the text changed: %q", got)
	}
}

func TestMentionsOfUnknownPeopleAreLeftOut(t *testing.T) {
	ctx := context.Background()
	accounts, err := openAccounts(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer closeAccounts(accounts)
	a := accounts[0]
	// An account that is not linked knows nobody.
	if got := a.mentionsIn(ctx, "hola @5215551111111 @5215551111111", map[string]string{}); len(got) != 0 {
		t.Errorf("mentions of unknown numbers: %v", got)
	}
	if got := a.namedMentions(ctx, "hola @5215551111111", ""); got != "hola @5215551111111" {
		t.Errorf("an unknown number changed: %q", got)
	}
}

func TestMentionsUser(t *testing.T) {
	mentioning := func(ids ...string) *waE2E.Message {
		return &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text: proto.String("hola"), ContextInfo: &waE2E.ContextInfo{MentionedJID: ids},
		}}
	}
	phone, lid := "5215551111111", "98765432109876"
	for name, tc := range map[string]struct {
		message *waE2E.Message
		want    bool
	}{
		"by phone number": {mentioning("5215551111111@s.whatsapp.net"), true},
		"by LID":          {mentioning("5215550000000@s.whatsapp.net", "98765432109876@lid"), true},
		"somebody else":   {mentioning("5215550000000@s.whatsapp.net"), false},
		"nobody":          {mentioning(), false},
		"no context":      {&waE2E.Message{Conversation: proto.String("hola")}, false},
		"a bad id":        {mentioning("not an id"), false},
	} {
		if got := mentionsUser(tc.message, phone, lid); got != tc.want {
			t.Errorf("%s: mentionsUser = %v, want %v", name, got, tc.want)
		}
	}
	if mentionsUser(mentioning("@s.whatsapp.net"), "") {
		t.Error("an empty user matched")
	}
}

func TestMentionsOfEveryone(t *testing.T) {
	ctx := context.Background()
	a := testAccount(t)
	group := types.NewJID("123", types.GroupServer)
	save := func(id, text string, mark uint32) *waE2E.Message {
		m := &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text: proto.String(text), ContextInfo: &waE2E.ContextInfo{NonJIDMentions: proto.Uint32(mark)}}}
		_, _, err := a.saveMessage(ctx, &events.Message{Message: m, Info: types.MessageInfo{ID: id, Timestamp: time.Now(),
			MessageSource: types.MessageSource{Chat: group, Sender: ana, IsGroup: true}}})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	for id, tc := range map[string]struct {
		text string
		mark uint32
		want string
	}{
		"spanish":     {"hola @todos, a@b.com", 1, "todos"},
		"an address":  {"a@b.com @everyone", 1, "everyone"},
		"by hand":     {"hola @todos", 0, ""},
		"no word":     {"hola", 1, ""},
		"not latin":   {"@все сюда", 1, "все"},
		"with number": {"@5215551111111 @all", 1, "all"},
	} {
		save(id, tc.text, tc.mark)
		stored, err := a.message(ctx, group.String(), id)
		if err != nil {
			t.Fatal(err)
		}
		var got string
		if len(stored.Mentions) > 0 {
			got = stored.Mentions[0].Token
		}
		if got != tc.want {
			t.Errorf("%s: mentions %q, want %q", id, got, tc.want)
		}
	}

	marked, plain := save("a", "@todos", 1), save("b", "@todos", 0)
	mute := func(until int64) {
		a.onAppState(ctx, []string{appstate.IndexMute, group.String()}, &waSyncAction.SyncActionValue{
			MuteAction: &waSyncAction.MuteAction{Muted: proto.Bool(true), MuteEveryoneMentionEndTimestamp: proto.Int64(until)}})
	}
	if !a.passesMute(ctx, group.String(), marked) || a.passesMute(ctx, group.String(), plain) {
		t.Error("only a marked mention of everyone passes a muted chat")
	}
	for until, want := range map[int64]bool{-1: false, time.Now().Add(time.Hour).UnixMilli(): false, time.Now().Add(-time.Hour).UnixMilli(): true, 0: true} {
		if mute(until); a.passesMute(ctx, group.String(), marked) != want {
			t.Errorf("muted until %d: passes = %v", until, !want)
		}
	}
}

func TestMentioningEveryone(t *testing.T) {
	for text, want := range map[string]uint32{"hi @all, bye": 1, "hi @allan": 0, "hi a@all": 0, "hi": 0} {
		if got := mentionContext(nil, text, []string{everyoneID}).GetNonJIDMentions(); got != want {
			t.Errorf("%q: mark %d, want %d", text, got, want)
		}
	}
	if c := mentionContext(nil, "hi @all", nil); c != nil {
		t.Errorf("typed by hand: %v", c)
	}

	group := func(n int, admin bool) []types.GroupParticipant {
		members := make([]types.GroupParticipant, n)
		members[0] = types.GroupParticipant{JID: types.NewJID("9", types.HiddenUserServer), PhoneNumber: me, IsAdmin: admin}
		members[1].IsAdmin = true
		return members
	}
	for _, tc := range []struct {
		size  int
		admin bool
		want  bool
	}{{32, false, true}, {33, false, false}, {33, true, true}} {
		if got := canMentionEveryone(group(tc.size, tc.admin), []string{me.User, ""}); got != tc.want {
			t.Errorf("%+v: %v", tc, got)
		}
	}
}

func TestEveryoneShowsInTheUsersLanguage(t *testing.T) {
	defer func(f func(string, ...any) string) { get = f }(get)
	get = func(s string, _ ...any) string { return map[string]string{"all": "todos"}[s] }
	ctx := context.Background()
	a := testAccount(t)
	if got := a.namedMentions(ctx, "hola @all", everyoneID); got != "hola @todos" {
		t.Error(got)
	}
	if got := a.namedMentions(ctx, "hola @all", ""); got != "hola @all" {
		t.Error("by hand:", got)
	}
}

func TestEditsKeepTheMentionOfEveryone(t *testing.T) {
	ctx := context.Background()
	a := testAccount(t)
	group := types.NewJID("123", types.GroupServer)
	marked := &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("@all hi"),
		ContextInfo: &waE2E.ContextInfo{NonJIDMentions: proto.Uint32(1)}}}
	if _, _, err := a.saveMessage(ctx, &events.Message{Message: marked, Info: types.MessageInfo{ID: "m", Timestamp: time.Now(),
		MessageSource: types.MessageSource{Chat: group, Sender: ana, IsGroup: true}}}); err != nil {
		t.Fatal(err)
	}
	for word, want := range map[string]int{"": 0, everyoneID: 1} {
		if err := a.setEdited(ctx, group.String(), "m", "@all bye", word); err != nil {
			t.Fatal(err)
		}
		if m, err := a.message(ctx, group.String(), "m"); err != nil || len(m.Mentions) != want {
			t.Errorf("edited with %q: %v %v", word, m, err)
		}
	}
}

func TestMentionedInKeepsOnlyWhatTheTextShows(t *testing.T) {
	text := "hola @98765432109876 y @5215551111111"
	got := mentionedIn(text, []string{"98765432109876@lid", "5215559999999@s.whatsapp.net", "not an id", "5215551111111:3@s.whatsapp.net"})
	want := []string{"98765432109876@lid", "5215551111111@s.whatsapp.net"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("mentionedIn = %v, want %v", got, want)
	}
}

func TestParticipantListSkipsTheUserAndSortsByName(t *testing.T) {
	members := []types.GroupParticipant{
		{JID: types.NewJID("111111", types.HiddenUserServer)},
		{JID: types.NewJID("222222", types.HiddenUserServer)},
		{JID: types.NewJID("333333", types.HiddenUserServer), PhoneNumber: types.NewJID("5215553333333", types.DefaultUserServer)},
		{JID: types.NewJID("444444", types.HiddenUserServer)},
		{JID: types.NewJID("555555", types.HiddenUserServer)},
	}
	names := map[string]string{"111111": "zoe", "222222": "Ana"}
	got := participantList(members, []string{"444444"}, func(j types.JID) string { return names[j.User] }, func(j types.JID) string { return map[string]string{"555555": "5215555555555"}[j.User] }, func(...types.JID) string { return "" })
	var order []string
	for _, p := range got {
		order = append(order, p.Name)
	}
	if want := []string{"+5215553333333", "+5215555555555", "Ana", "zoe"}; strings.Join(order, ",") != strings.Join(want, ",") {
		t.Errorf("names = %v, want %v", order, want)
	}
}
