package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/MawCeron/Wassup/daemon/ipc"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

const (
	// Voters told with each option of a message; the rest are asked for.
	previewVoters = 3
	allVoters     = -1
	// What WhatsApp allows in a poll.
	minPollOptions, maxPollOptions     = 2, 12
	maxQuestionLength, maxOptionLength = 255, 100
)

// pollOf returns the poll of a message, which WhatsApp puts in another field
// with each kind of poll it adds, or nil.
func pollOf(m *waE2E.Message) *waE2E.PollCreationMessage {
	for _, p := range []*waE2E.PollCreationMessage{m.GetPollCreationMessage(), m.GetPollCreationMessageV2(),
		m.GetPollCreationMessageV3(), m.GetPollCreationMessageV5(), m.GetPollCreationMessageV6()} {
		if p != nil {
			return p
		}
	}
	if inner := m.GetPollCreationMessageV4().GetMessage(); inner != nil {
		return pollOf(inner)
	}
	return nil
}

// pollEnd is when a poll stops taking votes, in Unix ms, or 0. Nothing
// documents the unit, so both seconds and milliseconds are understood.
func pollEnd(p *waE2E.PollCreationMessage) int64 {
	end := p.GetEndTime()
	if end > 0 && end < 1e11 { // In ms this would be before 1974.
		end *= 1000
	}
	return max(0, end)
}

func pollClosed(p *waE2E.PollCreationMessage, now time.Time) bool {
	end := pollEnd(p)
	return end > 0 && end <= now.UnixMilli()
}

func isQuiz(p *waE2E.PollCreationMessage) bool { return p.GetPollType() == waE2E.PollType_QUIZ }

// selectable is how many options a person can choose; 0 means all.
func selectable(p *waE2E.PollCreationMessage) uint32 {
	if isQuiz(p) {
		return 1
	}
	return p.GetSelectableOptionsCount()
}

func hasOption(p *waE2E.PollCreationMessage, name string) bool {
	return slices.ContainsFunc(p.GetOptions(), func(o *waE2E.PollCreationMessage_Option) bool { return o.GetOptionName() == name })
}

// optionHash stands for an option in a vote.
func optionHash(name string) []byte {
	sum := sha256.Sum256([]byte(name))
	return sum[:]
}

// pollVote is what a person chose.
type pollVote struct {
	voter  string
	hashes []byte
}

func (v pollVote) chose(option string) bool {
	return slices.ContainsFunc(slices.Collect(slices.Chunk(v.hashes, sha256.Size)), func(h []byte) bool {
		return bytes.Equal(h, optionHash(option))
	})
}

// votes reads the votes of a poll, oldest first.
func (a *account) votes(ctx context.Context, chat, id string) ([]pollVote, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT sender_jid, options FROM wassup_poll_votes
		WHERE chat_jid = ? AND message_id = ? ORDER BY timestamp_ms, sender_jid`, chat, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var votes []pollVote
	for rows.Next() {
		var v pollVote
		if err := rows.Scan(&v.voter, &v.hashes); err != nil {
			return nil, err
		}
		votes = append(votes, v)
	}
	return votes, rows.Err()
}

// saveVote records what a person chose, unless a later vote of theirs is
// already here. A person is one voter by phone number and by hidden id.
func (a *account) saveVote(ctx context.Context, chat, id string, voter types.JID, chosen [][]byte, ms int64) error {
	voter = a.byPhone(ctx, voter)
	if a.isOwn(voter.String()) && a.client.Store.ID != nil {
		voter = a.client.Store.ID.ToNonAD()
	}
	hashes := []byte{} // Not NULL.
	for _, h := range chosen {
		if len(h) == sha256.Size {
			hashes = append(hashes, h...)
		}
	}
	_, err := a.db.ExecContext(ctx, `INSERT INTO wassup_poll_votes (chat_jid, message_id, sender_jid, options, timestamp_ms)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT DO UPDATE SET options = excluded.options, timestamp_ms = excluded.timestamp_ms
		WHERE excluded.timestamp_ms >= timestamp_ms`, chat, id, voter.String(), hashes, ms)
	return err
}

func (a *account) removeVotes(ctx context.Context, chat, id string) error {
	_, err := a.db.ExecContext(ctx, `DELETE FROM wassup_poll_votes WHERE chat_jid = ? AND message_id = ?`, chat, id)
	return err
}

// showPoll is what the UI shows of the poll in msg, with up to limit of the
// people who chose each option, the latest first.
func (a *account) showPoll(ctx context.Context, msg *ipc.Message, p *waE2E.PollCreationMessage, limit int) (*ipc.Poll, error) {
	poll := &ipc.Poll{Selectable: selectable(p), EndMs: pollEnd(p), CanAdd: p.GetAllowAddOption(), Quiz: isQuiz(p), Anonymous: p.GetHideParticipantName()}
	votes, err := a.votes(ctx, msg.ChatJid, msg.Id)
	slices.Reverse(votes)
	answered := false
	for _, o := range p.GetOptions() {
		option := &ipc.PollOption{Name: o.GetOptionName()}
		for _, v := range votes {
			if !v.chose(option.Name) {
				continue
			}
			option.Votes++
			option.Mine = option.Mine || a.isOwn(v.voter)
			if !poll.Anonymous && (limit < 0 || len(option.Voters) < limit) {
				option.Voters = append(option.Voters, a.voter(ctx, v.voter))
			}
		}
		answered = answered || option.Mine
		poll.Options = append(poll.Options, option)
	}
	if poll.Quiz && (answered || msg.FromMe || pollClosed(p, time.Now())) {
		for _, o := range poll.Options {
			o.Correct = o.Name == p.GetCorrectAnswer().GetOptionName()
		}
	}
	return poll, err
}

// voter names a person who voted, by the id of their chat, which has the
// picture. Without a name, their number stands for it.
func (a *account) voter(ctx context.Context, id string) *ipc.Participant {
	person := &ipc.Participant{Jid: id}
	if a.isOwn(id) {
		person.Name, person.AvatarPath = tr("You"), a.ownAvatarPath(ctx)
	} else if jid, err := types.ParseJID(id); err == nil {
		person.Name = a.contactName(ctx, jid)
		if jid.Server == types.DefaultUserServer {
			person.Jid = a.contactChat(ctx, jid.User)
			person.Name = orLabel(person.Name, "+"+jid.User)
		}
		person.AvatarPath = a.personAvatar(person.Jid)
	}
	return person
}

// storedPoll reads the poll in a stored message, and that message without
// its content.
func (a *account) storedPoll(ctx context.Context, chat, id string) (*waE2E.PollCreationMessage, *ipc.Message, error) {
	msg := &ipc.Message{AccountId: a.id, ChatJid: chat, Id: id}
	var blob []byte
	err := a.db.QueryRowContext(ctx, `SELECT sender_jid, from_me, media FROM wassup_messages
		WHERE chat_jid = ? AND id = ?`, chat, id).Scan(&msg.SenderJid, &msg.FromMe, &blob)
	if err != nil {
		return nil, nil, err
	}
	var m waE2E.Message
	if err := proto.Unmarshal(blob, &m); err != nil {
		return nil, nil, err
	}
	if m.GetPollCreationMessage() == nil {
		return nil, nil, errors.New("this message is not a poll")
	}
	return m.GetPollCreationMessage(), msg, nil
}

func (a *account) pollChanged(ctx context.Context, chat, id string) (*ipc.PollChanged, error) {
	p, msg, err := a.storedPoll(ctx, chat, id)
	if err != nil {
		return nil, err
	}
	poll, err := a.showPoll(ctx, msg, p, previewVoters)
	return &ipc.PollChanged{AccountId: a.id, ChatJid: chat, MessageId: id, Poll: poll}, err
}

func (a *account) listVotes(ctx context.Context, chat, id string) (*ipc.PollVotes, error) {
	p, msg, err := a.storedPoll(ctx, chat, id)
	if err != nil {
		return nil, err
	}
	poll, err := a.showPoll(ctx, msg, p, allVoters)
	return &ipc.PollVotes{Question: p.GetName(), Poll: poll}, err
}

// onPollChange stores a vote or an added option. It reports whether the event
// was one, and returns the poll as it is now, or nil when it did not change.
func (a *account) onPollChange(ctx context.Context, e *events.Message) (*ipc.PollChanged, bool) {
	if changed, ok := a.onVote(ctx, e); ok {
		return changed, true
	}
	return a.onAddedOption(ctx, e)
}

// onVote stores a vote. It reports whether the event was one, and returns
// the poll as it is now, or nil when it is not here.
func (a *account) onVote(ctx context.Context, e *events.Message) (*ipc.PollChanged, bool) {
	u := e.Message.GetPollUpdateMessage()
	if u == nil {
		return nil, false
	}
	vote, err := a.client.DecryptPollVote(ctx, e)
	if err != nil {
		a.log.Warn("read vote", "id", e.Info.ID, "err", err)
		return nil, true
	}
	ms := u.GetSenderTimestampMS()
	if ms <= 0 {
		ms = e.Info.Timestamp.UnixMilli()
	}
	chat, id := e.Info.Chat.String(), u.GetPollCreationMessageKey().GetID()
	if err := a.saveVote(ctx, chat, id, e.Info.Sender, vote.GetSelectedOptions(), ms); err != nil {
		a.log.Warn("save vote", "err", err)
		return nil, true
	}
	changed, err := a.pollChanged(ctx, chat, id)
	if err != nil {
		return nil, true // The vote arrived before its poll, or without it.
	}
	return changed, true
}

// historyVotes stores the votes the phone sends with a poll of the history,
// which it has already decrypted.
func (a *account) historyVotes(ctx context.Context, poll types.MessageInfo, votes []*waWeb.PollUpdate) {
	for _, v := range votes {
		key := v.GetPollUpdateMessageKey()
		voter := poll.Chat
		if key.GetFromMe() {
			if a.client.Store.ID == nil {
				continue
			}
			voter = *a.client.Store.ID
		} else if key.GetParticipant() != "" {
			var err error
			if voter, err = types.ParseJID(key.GetParticipant()); err != nil {
				continue
			}
		} else if poll.IsGroup {
			continue // It does not say whose it is.
		}
		if err := a.saveVote(ctx, poll.Chat.String(), poll.ID, voter, v.GetVote().GetSelectedOptions(), v.GetSenderTimestampMS()); err != nil {
			a.log.Warn("save vote", "err", err)
		}
	}
}

// choose returns the options a person has chosen after choosing one more, or
// taking it back.
func choose(p *waE2E.PollCreationMessage, before []string, option string, chosen bool, now time.Time) ([]string, error) {
	limit := int(selectable(p))
	switch {
	case !hasOption(p, option):
		return nil, errors.New("the poll does not have this option")
	case pollClosed(p, now):
		return nil, errors.New(tr("This poll is closed"))
	case isQuiz(p) && len(before) > 0:
		return nil, errors.New(tr("An answer to a quiz cannot be changed"))
	}
	after := slices.DeleteFunc(slices.Clone(before), func(o string) bool { return o == option })
	if !chosen {
		return after, nil
	}
	if limit == 1 {
		return []string{option}, nil
	}
	if limit > 0 && len(after) >= limit {
		return nil, errors.New(tr("No more options can be chosen in this poll"))
	}
	return append(after, option), nil
}

// vote chooses an option of a poll for the user, or takes it back, and
// returns the poll as it is now.
func (a *account) vote(ctx context.Context, chat, id, option string, chosen bool) (*ipc.PollChanged, error) {
	a.polls.Lock()
	defer a.polls.Unlock()
	if !a.client.IsLoggedIn() {
		return nil, errors.New("account is not connected")
	}
	p, msg, err := a.storedPoll(ctx, chat, id)
	if err != nil {
		return nil, err
	}
	votes, err := a.votes(ctx, chat, id)
	if err != nil {
		return nil, err
	}
	var before []string
	for _, v := range votes {
		if a.isOwn(v.voter) {
			for _, o := range p.GetOptions() {
				if v.chose(o.GetOptionName()) {
					before = append(before, o.GetOptionName())
				}
			}
		}
	}
	after, err := choose(p, before, option, chosen, time.Now())
	if err != nil {
		return nil, err
	}
	info, err := pollInfo(msg)
	if err != nil {
		return nil, err
	}
	content, err := a.client.BuildPollVote(ctx, info, after)
	if err != nil {
		return nil, err
	}
	if _, err := a.client.SendMessage(ctx, info.Chat, content); err != nil {
		return nil, err
	}
	update := content.GetPollUpdateMessage()
	hashes := make([][]byte, len(after))
	for i, o := range after {
		hashes[i] = optionHash(o)
	}
	if err := a.saveVote(ctx, chat, id, *a.client.Store.ID, hashes, update.GetSenderTimestampMS()); err != nil {
		return nil, err
	}
	return a.pollChanged(ctx, chat, id)
}

// pollInfo says which message a vote is for.
func pollInfo(msg *ipc.Message) (*types.MessageInfo, error) {
	chat, err := types.ParseJID(msg.ChatJid)
	if err != nil {
		return nil, err
	}
	sender, err := types.ParseJID(msg.SenderJid)
	if err != nil {
		return nil, err
	}
	return &types.MessageInfo{ID: msg.Id, MessageSource: types.MessageSource{
		Chat: chat, Sender: sender, IsFromMe: msg.FromMe, IsGroup: chat.Server == types.GroupServer}}, nil
}

// pollContent builds the poll a user creates.
func (a *account) pollContent(r *ipc.SendPoll, now time.Time) (*waE2E.Message, error) {
	question := strings.TrimSpace(r.GetQuestion())
	if question == "" || utf8.RuneCountInString(question) > maxQuestionLength {
		return nil, errors.New("a poll needs a question of up to 255 characters")
	}
	var options []string
	for _, o := range r.GetOptions() {
		if o = strings.TrimSpace(o); o == "" || utf8.RuneCountInString(o) > maxOptionLength || slices.Contains(options, o) {
			return nil, errors.New("the options must be different and have up to 100 characters")
		}
		options = append(options, o)
	}
	if len(options) < minPollOptions || len(options) > maxPollOptions {
		return nil, errors.New("a poll needs 2 to 12 options")
	}
	if r.GetEndMs() != 0 && r.GetEndMs() <= now.UnixMilli() {
		return nil, errors.New(tr("The closing date has passed"))
	}
	choices := 1
	if r.GetMultiple() && r.Correct == nil {
		choices = 0
	}
	content := a.client.BuildPollCreation(question, options, choices)
	p := content.PollCreationMessage
	if r.GetEndMs() != 0 {
		p.EndTime = proto.Int64(r.GetEndMs() / 1000)
	}
	if r.Correct != nil {
		if int(r.GetCorrect()) >= len(options) {
			return nil, errors.New("a quiz needs a correct answer")
		}
		p.PollType, p.CorrectAnswer = waE2E.PollType_QUIZ.Enum(), p.Options[r.GetCorrect()]
	} else if r.GetCanAdd() {
		p.AllowAddOption = proto.Bool(true)
	}
	return content, nil
}

// addOption puts an option someone added in a stored poll. It changes nothing
// when the poll has it already.
func (a *account) addOption(ctx context.Context, chat, id, option string) error {
	p, _, err := a.storedPoll(ctx, chat, id)
	if err != nil || hasOption(p, option) {
		return err
	}
	p.Options = append(p.Options, &waE2E.PollCreationMessage_Option{OptionName: &option})
	blob, err := proto.Marshal(&waE2E.Message{PollCreationMessage: p})
	if err != nil {
		return err
	}
	_, err = a.db.ExecContext(ctx, `UPDATE wassup_messages SET media = ? WHERE chat_jid = ? AND id = ?`, blob, chat, id)
	return err
}

// canAddOption says why an option cannot be added to a poll, if so.
func canAddOption(p *waE2E.PollCreationMessage, option string, now time.Time) error {
	switch {
	case !p.GetAllowAddOption() || isQuiz(p):
		return errors.New("this poll does not take more options")
	case pollClosed(p, now):
		return errors.New(tr("This poll is closed"))
	case option == "" || utf8.RuneCountInString(option) > maxOptionLength:
		return errors.New("an option has 1 to 100 characters")
	case len(p.GetOptions()) >= maxPollOptions:
		return errors.New(tr("This poll already has all the options it can have"))
	}
	return nil
}

// onAddedOption stores an option that someone added to a poll.
func (a *account) onAddedOption(ctx context.Context, e *events.Message) (*ipc.PollChanged, bool) {
	secret := e.Message.GetSecretEncryptedMessage()
	if secret.GetSecretEncType() != waE2E.SecretEncryptedMessage_POLL_ADD_OPTION {
		return nil, false
	}
	content, err := a.client.DecryptSecretEncryptedMessage(ctx, e)
	if err != nil {
		a.log.Warn("read poll option", "id", e.Info.ID, "err", err)
		return nil, true
	}
	a.polls.Lock()
	defer a.polls.Unlock()
	chat, id := e.Info.Chat.String(), secret.GetTargetMessageKey().GetID()
	option := content.GetPollAddOptionMessage().GetAddOption().GetOptionName()
	p, _, err := a.storedPoll(ctx, chat, id)
	if err != nil {
		return nil, true // Its poll is not here.
	}
	if err = canAddOption(p, option, e.Info.Timestamp); err == nil {
		err = a.addOption(ctx, chat, id, option)
	}
	if err != nil {
		a.log.Warn("add poll option", "id", e.Info.ID, "err", err)
		return nil, true
	}
	changed, err := a.pollChanged(ctx, chat, id)
	if err != nil {
		return nil, true
	}
	return changed, true
}

// sendPollOption adds an option to a poll, for everyone.
func (a *account) sendPollOption(ctx context.Context, chat, id, option string) (*ipc.PollChanged, error) {
	a.polls.Lock()
	defer a.polls.Unlock()
	if !a.client.IsLoggedIn() {
		return nil, errors.New("account is not connected")
	}
	p, msg, err := a.storedPoll(ctx, chat, id)
	if err != nil {
		return nil, err
	}
	option = strings.TrimSpace(option)
	if err := canAddOption(p, option, time.Now()); err != nil {
		return nil, err
	}
	if hasOption(p, option) {
		return nil, errors.New(tr("The poll already has this option"))
	}
	content, info, err := a.addedOption(ctx, msg, option)
	if err != nil {
		return nil, err
	}
	if _, err := a.client.SendMessage(ctx, info.Chat, content); err != nil {
		return nil, err
	}
	if err := a.addOption(ctx, chat, id, option); err != nil {
		return nil, err
	}
	return a.pollChanged(ctx, chat, id)
}

// addedOption builds the message that adds an option to the poll in msg.
// whatsmeow reads these messages but has no function to make them, so this
// uses the internal one behind votes, which can change in an update.
func (a *account) addedOption(ctx context.Context, msg *ipc.Message, option string) (*waE2E.Message, *types.MessageInfo, error) {
	info, err := pollInfo(msg)
	if err != nil {
		return nil, nil, err
	}
	key := &waCommon.MessageKey{RemoteJID: &msg.ChatJid, FromMe: &msg.FromMe, ID: &msg.Id}
	if info.IsGroup {
		key.Participant = &msg.SenderJid
	}
	plain, err := proto.Marshal(&waE2E.Message{PollAddOptionMessage: &waE2E.PollAddOptionMessage{
		PollCreationMessageKey: key, AddOption: &waE2E.PollCreationMessage_Option{OptionName: &option}}})
	if err != nil {
		return nil, nil, err
	}
	// The user goes by the kind of id the chat uses.
	own := a.client.Store.LID
	if info.Sender.Server == types.DefaultUserServer {
		own = *a.client.Store.ID
	}
	payload, iv, err := a.client.DangerousInternals().EncryptMsgSecret(ctx, own, info.Chat, info.Sender, info.ID, whatsmeow.EncSecretPollAddOption, plain)
	if err != nil {
		return nil, nil, err
	}
	return &waE2E.Message{SecretEncryptedMessage: &waE2E.SecretEncryptedMessage{TargetMessageKey: key, EncPayload: payload, EncIV: iv,
		SecretEncType: waE2E.SecretEncryptedMessage_POLL_ADD_OPTION.Enum()}}, info, nil
}
