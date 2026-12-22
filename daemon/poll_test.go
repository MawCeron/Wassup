package main

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MawCeron/Wassup/daemon/ipc"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// oneSecret stands for the keys whatsmeow keeps of each message.
type oneSecret struct {
	store.MsgSecretStore
	sender types.JID
}

func (s oneSecret) GetMessageSecret(context.Context, types.JID, types.JID, types.MessageID) ([]byte, types.JID, error) {
	return []byte("0123456789abcdef0123456789abcdef"), s.sender, nil
}

var (
	me   = types.NewJID("15550100009", types.DefaultUserServer)
	ana  = types.NewJID("15550100000", types.DefaultUserServer)
	luis = types.NewJID("15550100001", types.DefaultUserServer)
	club = types.NewJID("120363000000000001", types.GroupServer)
)

func pollAccount(t *testing.T) *account {
	t.Helper()
	a := testAccount(t)
	own := me
	a.client.Store.ID = &own
	a.client.Store.MsgSecrets = oneSecret{sender: ana}
	return a
}

func dayPoll(options ...string) *waE2E.PollCreationMessage {
	p := &waE2E.PollCreationMessage{Name: proto.String("Which day?")}
	for _, o := range options {
		p.Options = append(p.Options, &waE2E.PollCreationMessage_Option{OptionName: proto.String(o)})
	}
	return p
}

func savePoll(t *testing.T, a *account, id string, m *waE2E.Message) *ipc.Message {
	t.Helper()
	saved, _, err := a.saveMessage(context.Background(), &events.Message{Message: m, Info: types.MessageInfo{
		ID: id, Timestamp: time.Now(), MessageSource: types.MessageSource{Chat: club, Sender: ana, IsGroup: true}}})
	if err != nil || saved == nil {
		t.Fatalf("%v %v", saved, err)
	}
	read, err := a.message(context.Background(), club.String(), id)
	if err != nil || !proto.Equal(read.Poll, saved.Poll) || read.Text != saved.Text {
		t.Fatalf("read %v, saved %v, %v", read, saved, err)
	}
	return read
}

// voteOf builds the encrypted vote that reaches the daemon from a person.
func voteOf(t *testing.T, a *account, voter types.JID, id string, options ...string) *events.Message {
	t.Helper()
	other := testAccount(t)
	other.client.Store.ID = &voter
	other.client.Store.MsgSecrets = a.client.Store.MsgSecrets
	m, err := other.client.BuildPollVote(context.Background(), &types.MessageInfo{ID: id,
		MessageSource: types.MessageSource{Chat: club, Sender: ana, IsGroup: true, IsFromMe: voter == ana}}, options)
	if err != nil {
		t.Fatal(err)
	}
	return &events.Message{Message: m, Info: types.MessageInfo{ID: "vote" + voter.User, Timestamp: time.Now(),
		MessageSource: types.MessageSource{Chat: club, Sender: voter, IsGroup: true, IsFromMe: voter == me}}}
}

// tally is each option's votes, with * on the user's.
func tally(p *ipc.Poll) string {
	var out []string
	for _, o := range p.GetOptions() {
		s := o.Name + "=" + string(rune('0'+o.Votes))
		if o.Mine {
			s += "*"
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

func TestPollsOfEveryKindAreShown(t *testing.T) {
	a := pollAccount(t)
	p := dayPoll("Sat", "Sun")
	p.SelectableOptionsCount = proto.Uint32(1)
	for name, m := range map[string]*waE2E.Message{
		"1": {PollCreationMessage: p}, "2": {PollCreationMessageV2: p}, "3": {PollCreationMessageV3: p},
		"4": {PollCreationMessageV4: &waE2E.FutureProofMessage{Message: &waE2E.Message{PollCreationMessage: p}}},
		"5": {PollCreationMessageV5: p}, "6": {PollCreationMessageV6: p},
	} {
		msg := savePoll(t, a, name, m)
		if msg.Text != "Which day?" || tally(msg.Poll) != "Sat=0 Sun=0" || msg.Poll.Selectable != 1 || msg.Poll.EndMs != 0 {
			t.Fatalf("version %s: %v", name, msg)
		}
	}
	chats, err := a.listChats(context.Background())
	if err != nil || chats[0].LastMessage != "[Poll] Which day?" {
		t.Fatalf("%v %v", chats, err)
	}
}

func TestVotesAreCountedOncePerPerson(t *testing.T) {
	ctx := context.Background()
	a := pollAccount(t)
	savePoll(t, a, "p", &waE2E.Message{PollCreationMessageV3: dayPoll("Sat", "Sun")})
	check := func(e *events.Message, want string) *ipc.Poll {
		t.Helper()
		changed, isVote := a.onVote(ctx, e)
		if !isVote || changed == nil || changed.MessageId != "p" || tally(changed.Poll) != want {
			t.Fatalf("%v %v, want %s", isVote, changed, want)
		}
		return changed.Poll
	}
	first := voteOf(t, a, luis, "p", "Sat")
	check(first, "Sat=1 Sun=0")
	check(voteOf(t, a, ana, "p", "Sat", "Sun"), "Sat=2 Sun=1")
	check(voteOf(t, a, me, "p", "Sun"), "Sat=2 Sun=2*")
	time.Sleep(2 * time.Millisecond)
	check(voteOf(t, a, luis, "p", "Sun"), "Sat=1 Sun=3*") // Changed their mind.
	check(first, "Sat=1 Sun=3*")                          // The older vote, delivered again.
	time.Sleep(2 * time.Millisecond)
	check(voteOf(t, a, me, "p"), "Sat=1 Sun=2") // Took it back.
	// Luis by hidden id is the same person.
	lid := types.NewJID("999", types.HiddenUserServer)
	a.client.Store.LIDs = knownLID{lid: lid, pn: luis}
	if err := a.saveVote(ctx, club.String(), "p", lid, [][]byte{optionHash("Sat")}, time.Now().UnixMilli()+1); err != nil {
		t.Fatal(err)
	}
	votes, err := a.listVotes(ctx, club.String(), "p")
	if err != nil || votes.Question != "Which day?" || tally(votes.Poll) != "Sat=2 Sun=1" || len(votes.Poll.Options[0].Voters) != 2 {
		t.Fatalf("%v %v", votes, err)
	}

	if m, ok := a.onVote(ctx, &events.Message{Message: &waE2E.Message{Conversation: proto.String("hi")}}); ok || m != nil {
		t.Fatal("a text is not a vote")
	}
	// A vote for a poll that is not here is taken and says nothing.
	if m, ok := a.onVote(ctx, voteOf(t, a, luis, "other", "Sat")); !ok || m != nil {
		t.Fatalf("%v %v", m, ok)
	}
	if _, err := a.removeMessage(ctx, club.String(), "p"); err != nil {
		t.Fatal(err)
	}
	if left, _ := a.votes(ctx, club.String(), "p"); len(left) != 0 {
		t.Fatalf("votes left: %v", left)
	}
}

// A vote is kept by phone number, but the voter's chat, and so their picture,
// can be stored by hidden id.
func TestVotersHaveThePictureOfTheirChat(t *testing.T) {
	ctx := context.Background()
	a := pollAccount(t)
	a.avatarDir = t.TempDir()
	lid := types.NewJID("999", types.HiddenUserServer)
	a.client.Store.LIDs = knownLID{lid: lid, pn: luis}
	if _, err := a.db.ExecContext(ctx, `INSERT INTO wassup_chats (jid, name, is_group) VALUES (?, 'Luis', 0)`, lid.String()); err != nil {
		t.Fatal(err)
	}
	picture := a.avatarPath(lid.String(), "123")
	if err := os.WriteFile(picture, []byte("jpeg"), 0o600); err != nil {
		t.Fatal(err)
	}
	savePoll(t, a, "p", &waE2E.Message{PollCreationMessage: dayPoll("Sat", "Sun")})
	changed, _ := a.onVote(ctx, voteOf(t, a, luis, "p", "Sat"))
	if v := changed.Poll.Options[0].Voters[0]; v.AvatarPath != picture || v.Jid != lid.String() || v.Name != "+15550100001" {
		t.Fatalf("%v", v)
	}
}

func TestHistoryBringsVotes(t *testing.T) {
	ctx := context.Background()
	a := pollAccount(t)
	vote := func(key *waCommon.MessageKey, option string) *waWeb.PollUpdate {
		return &waWeb.PollUpdate{PollUpdateMessageKey: key, SenderTimestampMS: proto.Int64(1),
			Vote: &waE2E.PollVoteMessage{SelectedOptions: [][]byte{optionHash(option)}}}
	}
	a.historyVotes(ctx, types.MessageInfo{ID: "p", MessageSource: types.MessageSource{Chat: club, IsGroup: true}}, []*waWeb.PollUpdate{
		vote(&waCommon.MessageKey{FromMe: proto.Bool(true)}, "Sat"),
		vote(&waCommon.MessageKey{Participant: proto.String(luis.String())}, "Sun"),
		vote(&waCommon.MessageKey{}, "Sun"), // Nobody's.
	})
	if m := savePoll(t, a, "p", &waE2E.Message{PollCreationMessage: dayPoll("Sat", "Sun")}); tally(m.Poll) != "Sat=1* Sun=1" {
		t.Fatal(tally(m.Poll))
	}
}

func TestQuizHidesItsAnswerUntilAnswered(t *testing.T) {
	ctx := context.Background()
	a := pollAccount(t)
	p := dayPoll("4", "5")
	p.PollType, p.CorrectAnswer = waE2E.PollType_QUIZ.Enum(), p.Options[0]
	m := savePoll(t, a, "p", &waE2E.Message{PollCreationMessageV5: p})
	if !m.Poll.Quiz || m.Poll.Selectable != 1 || m.Poll.Options[0].Correct {
		t.Fatalf("%v", m.Poll)
	}
	changed, _ := a.onVote(ctx, voteOf(t, a, luis, "p", "4"))
	if changed.Poll.Options[0].Correct {
		t.Fatal("told by someone else's answer")
	}
	changed, _ = a.onVote(ctx, voteOf(t, a, me, "p", "5"))
	if !changed.Poll.Options[0].Correct || changed.Poll.Options[1].Correct {
		t.Fatalf("%v", changed.Poll)
	}
}

func TestAnonymousPollsDoNotNameVoters(t *testing.T) {
	a := pollAccount(t)
	p := dayPoll("Sat", "Sun")
	p.HideParticipantName = proto.Bool(true)
	savePoll(t, a, "p", &waE2E.Message{PollCreationMessage: p})
	changed, _ := a.onVote(context.Background(), voteOf(t, a, luis, "p", "Sat"))
	votes, err := a.listVotes(context.Background(), club.String(), "p")
	if err != nil || !votes.Poll.Anonymous || votes.Poll.Options[0].Votes != 1 || len(votes.Poll.Options[0].Voters)+len(changed.Poll.Options[0].Voters) != 0 {
		t.Fatalf("%v %v", votes, err)
	}
}

func TestChoosingOptions(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	many, one, two, quiz, closed := dayPoll("a", "b", "c"), dayPoll("a", "b", "c"), dayPoll("a", "b", "c"), dayPoll("a", "b"), dayPoll("a", "b")
	one.SelectableOptionsCount, two.SelectableOptionsCount = proto.Uint32(1), proto.Uint32(2)
	quiz.PollType = waE2E.PollType_QUIZ.Enum()
	closed.EndTime = proto.Int64(now.Unix() - 1)
	for _, c := range []struct {
		name   string
		poll   *waE2E.PollCreationMessage
		before []string
		option string
		chosen bool
		want   []string
		fails  bool
	}{
		{"add", many, []string{"a"}, "b", true, []string{"a", "b"}, false},
		{"same again", many, []string{"a"}, "a", true, []string{"a"}, false},
		{"take back", many, []string{"a", "b"}, "a", false, []string{"b"}, false},
		{"change", one, []string{"a"}, "b", true, []string{"b"}, false},
		{"over the limit", two, []string{"a", "b"}, "c", true, nil, true},
		{"unknown", many, nil, "z", true, nil, true},
		{"closed", closed, nil, "a", true, nil, true},
		{"answer", quiz, nil, "a", true, []string{"a"}, false},
		{"answer again", quiz, []string{"a"}, "b", true, nil, true},
		{"take an answer back", quiz, []string{"a"}, "a", false, nil, true},
	} {
		got, err := choose(c.poll, c.before, c.option, c.chosen, now)
		if (err != nil) != c.fails || !slices.Equal(got, c.want) {
			t.Errorf("%s: %v %v", c.name, got, err)
		}
	}
	for _, end := range []int64{1_800_000_000, 1_800_000_000_000} {
		if got := pollEnd(&waE2E.PollCreationMessage{EndTime: &end}); got != 1_800_000_000_000 {
			t.Errorf("end %d read as %d", end, got)
		}
	}
}

func TestForwardedPollStartsAnew(t *testing.T) {
	p := dayPoll("a", "b")
	p.EndTime = proto.Int64(1)
	blob, _ := proto.Marshal(&waE2E.Message{PollCreationMessage: p})
	m, err := forwardContent("", blob, nil, 0)
	if err != nil || len(m.GetMessageContextInfo().GetMessageSecret()) != 32 || m.PollCreationMessage.EndTime != nil ||
		!m.PollCreationMessage.GetContextInfo().GetIsForwarded() || len(m.PollCreationMessage.Options) != 2 {
		t.Fatalf("%v %v", m, err)
	}
}

func TestCreatedPolls(t *testing.T) {
	a := pollAccount(t)
	now := time.UnixMilli(1_800_000_000_000)
	m, err := a.pollContent(&ipc.SendPoll{Question: " Which day? ", Options: []string{"Sat", " Sun "}, EndMs: now.UnixMilli() + 60_000, CanAdd: true}, now)
	if err != nil {
		t.Fatal(err)
	}
	p := m.PollCreationMessage
	if p.GetName() != "Which day?" || p.Options[1].GetOptionName() != "Sun" || p.GetSelectableOptionsCount() != 1 || !p.GetAllowAddOption() ||
		pollEnd(p) != now.UnixMilli()+60_000 || isQuiz(p) || len(m.GetMessageContextInfo().GetMessageSecret()) != 32 {
		t.Fatalf("%v", m)
	}
	m, err = a.pollContent(&ipc.SendPoll{Question: "2+2?", Options: []string{"4", "5"}, Multiple: true, CanAdd: true, Correct: proto.Uint32(0)}, now)
	if err != nil || !isQuiz(m.PollCreationMessage) || m.PollCreationMessage.GetCorrectAnswer().GetOptionName() != "4" ||
		m.PollCreationMessage.GetSelectableOptionsCount() != 1 || m.PollCreationMessage.GetAllowAddOption() {
		t.Fatalf("%v %v", m, err)
	}
	if m, err = a.pollContent(&ipc.SendPoll{Question: "x", Options: []string{"a", "b"}, Multiple: true}, now); err != nil || selectable(m.PollCreationMessage) != 0 {
		t.Fatalf("%v %v", m, err)
	}
	for name, r := range map[string]*ipc.SendPoll{
		"no question": {Options: []string{"a", "b"}},
		"one option":  {Question: "x", Options: []string{"a"}},
		"repeated":    {Question: "x", Options: []string{"a", "a "}},
		"empty":       {Question: "x", Options: []string{"a", " "}},
		"too many":    {Question: "x", Options: strings.Split("abcdefghijklm", "")},
		"past":        {Question: "x", Options: []string{"a", "b"}, EndMs: 1},
		"no answer":   {Question: "x", Options: []string{"a", "b"}, Correct: proto.Uint32(2)},
	} {
		if m, err := a.pollContent(r, now); err == nil {
			t.Errorf("%s: %v", name, m)
		}
	}
}

func TestAddedOptions(t *testing.T) {
	ctx := context.Background()
	a := pollAccount(t)
	open := dayPoll("Sat", "Sun")
	open.AllowAddOption = proto.Bool(true)
	savePoll(t, a, "open", &waE2E.Message{PollCreationMessage: open})
	savePoll(t, a, "fixed", &waE2E.Message{PollCreationMessage: dayPoll("Sat", "Sun")})
	added := func(id, option string) *events.Message {
		t.Helper()
		other := testAccount(t)
		own := luis
		other.client.Store.ID, other.client.Store.MsgSecrets = &own, a.client.Store.MsgSecrets
		m, _, err := other.addedOption(ctx, &ipc.Message{Id: id, ChatJid: club.String(), SenderJid: ana.String()}, option)
		if err != nil {
			t.Fatal(err)
		}
		return &events.Message{Message: m, Info: types.MessageInfo{Timestamp: time.Now(), MessageSource: types.MessageSource{Chat: club, Sender: luis, IsGroup: true}}}
	}
	// Someone's vote for it can arrive first.
	a.onPollChange(ctx, voteOf(t, a, luis, "open", "Mon"))
	for range 2 { // Delivered twice, added once.
		if changed, ok := a.onPollChange(ctx, added("open", "Mon")); !ok || changed == nil || tally(changed.Poll) != "Sat=0 Sun=0 Mon=1" {
			t.Fatalf("%v %v", ok, changed)
		}
	}
	for _, e := range []*events.Message{added("fixed", "Mon"), added("open", ""), added("other", "Mon")} {
		if changed, ok := a.onPollChange(ctx, e); !ok || changed != nil {
			t.Fatalf("%v %v", ok, changed)
		}
	}
	if m, err := a.message(ctx, club.String(), "fixed"); err != nil || len(m.Poll.Options) != 2 {
		t.Fatalf("%v %v", m, err)
	}
	full := dayPoll(strings.Split("abcdefghijkl", "")...)
	full.AllowAddOption = proto.Bool(true)
	if canAddOption(full, "m", time.Now()) == nil {
		t.Fatal("a poll with 13 options")
	}
}
