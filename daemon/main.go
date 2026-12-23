package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/MawCeron/Wassup/daemon/ipc"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/encoding/protodelim"
	"google.golang.org/protobuf/proto"
)

func main() {
	debug := flag.Bool("debug", false, "log every request")
	flag.Parse()
	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	opts := &slog.HandlerOptions{Level: level}
	// systemd sets JOURNAL_STREAM when stderr goes to the journal, which
	// stamps every line already.
	if os.Getenv("JOURNAL_STREAM") != "" {
		opts.ReplaceAttr = func(groups []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey && len(groups) == 0 {
				return slog.Attr{}
			}
			return a
		}
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, opts)))

	if err := run(); err != nil {
		slog.Error("startup failed", "err", err)
		os.Exit(1)
	}
}

func run() error {
	data, err := xdgDir("XDG_DATA_HOME", ".local/share")
	if err != nil {
		return err
	}
	cache, err := xdgDir("XDG_CACHE_HOME", ".cache")
	if err != nil {
		return err
	}
	configDir, err := xdgDir("XDG_CONFIG_HOME", ".config")
	if err != nil {
		return err
	}
	cfg, err := loadConfig(configDir)
	if err != nil {
		return err
	}
	initLocale(cfg.Language)
	// Listen first: it refuses to start if another daemon already owns the databases.
	ln, err := listen()
	if err != nil {
		return err
	}
	accounts, err := openAccounts(context.Background(), data)
	if err != nil {
		ln.Close()
		return err
	}
	defer closeAccounts(accounts)
	for _, a := range accounts {
		a.mediaDir = filepath.Join(cache, "media", a.id)
		a.avatarDir = filepath.Join(cache, "avatars", a.id)
		a.mediaCacheMB.Store(int32(cfg.MediaCacheMB))
		a.linkPreviews.Store(!cfg.NoLinkPreviews)
		a.maps.Store(!cfg.NoMaps)
		for _, dir := range []string{a.mediaDir, a.avatarDir} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				closeAccounts(accounts)
				return err
			}
		}
	}
	for _, a := range accounts {
		removeLeftovers(a.mediaDir, a.avatarDir)
	}
	d := newDaemon(accounts, newNotifier(cfg.HideNotificationContent))
	d.configDir, d.config = configDir, cfg
	d.tray.setEnabled(!cfg.HideTrayIcon)
	d.refreshTray()
	go d.sweepExpired(context.Background())
	for _, a := range accounts {
		if a.client.Store.ID != nil {
			// Without network at login, keep retrying in the background.
			a.client.InitialAutoReconnect = true
			if err := a.client.Connect(); err != nil {
				slog.Warn("connect", "account", a.id, "err", err)
			}
		}
	}
	slog.Info("started", "socket", ln.Addr(), "data", data, "cache", cache, "accounts", len(accounts))
	d.stop = func() { ln.Close() }
	d.serve(ln)
	d.wait() // Tray refreshes read the databases, which are closed next.
	// A clean exit, so systemd does not restart it; the socket unit
	// starts it again when the UI next connects.
	slog.Info("quit")
	return nil
}

// xdgDir returns and creates the wassup directory under an XDG base
// directory. It is owner-only because it will hold account keys.
func xdgDir(env, fallback string) (string, error) {
	base := os.Getenv(env)
	// The XDG spec says relative paths are invalid and must be ignored.
	if !filepath.IsAbs(base) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, fallback)
	}
	dir := filepath.Join(base, "wassup")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// MkdirAll leaves an existing directory's mode alone.
	return dir, os.Chmod(dir, 0o700)
}

func socketPath() (string, error) {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		// No fallback to /tmp: it is shared with other users.
		return "", errors.New("XDG_RUNTIME_DIR is not set")
	}
	return filepath.Join(dir, "wassup.sock"), nil
}

func listen() (net.Listener, error) {
	// Started by wassupd.socket: systemd already listens and hands the
	// socket over as file descriptor 3.
	if os.Getenv("LISTEN_PID") == strconv.Itoa(os.Getpid()) && os.Getenv("LISTEN_FDS") == "1" {
		f := os.NewFile(3, "wassup.sock")
		defer f.Close()
		return net.FileListener(f)
	}
	path, err := socketPath()
	if err != nil {
		return nil, err
	}
	if c, err := net.Dial("unix", path); err == nil {
		c.Close()
		return nil, fmt.Errorf("another daemon is already listening on %s", path)
	}
	// Nobody answers, so any file left there is stale.
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	// XDG_RUNTIME_DIR is already 0700; this keeps the socket private even if it is not.
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// daemon serves the IPC clients and pushes account events to all of them.
type daemon struct {
	accounts []*account
	notify   *notifier
	// Tray refreshes in flight, which read the accounts' databases.
	background sync.WaitGroup
	// TODO: one lock for every socket write; per-connection queues if a slow UI ever stalls the others.
	mu    sync.Mutex
	conns map[net.Conn]struct{}
	// Chat each UI is showing, as "account/chat", so it is not notified.
	active map[net.Conn]string
	// Stops serve; set by run.
	stop func()
	tray tray
	// Preferences, saved to configDir/config.json when changed.
	configMu  sync.Mutex
	configDir string
	config    config
}

func newDaemon(accounts []*account, notify *notifier) *daemon {
	d := &daemon{accounts: accounts, notify: notify, conns: map[net.Conn]struct{}{}, active: map[net.Conn]string{}}
	for _, a := range accounts {
		a.client.AddEventHandler(func(evt any) {
			switch e := evt.(type) {
			case *events.Connected, *events.Disconnected, *events.LoggedOut, *events.StreamReplaced:
				if _, ok := e.(*events.Connected); ok {
					a.connectedAt.Store(time.Now().UnixMilli())
					go a.resyncAppState(context.Background())
					d.fetchOwnAvatar(a)
				} else {
					a.connectedAt.Store(0)
				}
				if _, ok := e.(*events.LoggedOut); ok {
					a.loggedOut()
				}
				d.broadcast(&ipc.Event{Kind: &ipc.Event_AccountChanged{AccountChanged: a.info()}})
			case *events.HistorySync:
				if chats := a.onHistory(context.Background(), e.Data); len(chats) > 0 {
					d.broadcast(historyAdded(a.id, chats))
				}
			case *events.AppStateSyncError:
				// Fetching again gets the same bad state; the phone has a good copy.
				if errors.Is(e.Error, appstate.ErrMismatchingLTHash) {
					go a.recoverAppState(context.Background(), e.Name)
				}
			case *events.AppStateSyncComplete:
				// Every entry of the collection came as an AppState event first.
				if e.Recovery {
					a.log.Info("app state recovered", "patch", e.Name, "version", e.Version)
				}
				a.appStateReplayedWhole(context.Background(), e.Name)
			case *events.AppState:
				if chat := a.onAppState(context.Background(), e.Index, e.SyncActionValue); chat != nil {
					d.broadcast(&ipc.Event{Kind: &ipc.Event_ChatChanged{ChatChanged: chat}})
				}
			case *events.GroupInfo:
				if g := e.Ephemeral; g != nil {
					timer := g.DisappearingTimer
					if !g.IsEphemeral {
						timer = 0
					}
					a.setDisappearing(context.Background(), e.JID.String(), timer)
				}
			case *events.Picture:
				// One request for the new picture, so open UIs show it right away.
				if err := a.forgetAvatar(context.Background(), e.JID.String()); err != nil {
					a.log.Warn("picture changed", "chat", e.JID, "err", err)
				}
				d.fetchAvatar(a, e.JID.String())
			case *events.Receipt:
				// TODO: in groups WhatsApp waits for every member; this takes the first receipt.
				status := receiptStatus(e.Type)
				if status == ipc.MessageStatus_MESSAGE_STATUS_UNSPECIFIED {
					return
				}
				changed, err := a.advanceStatus(context.Background(), e.MessageIDs, status)
				if err != nil {
					a.log.Error("message status", "err", err)
				}
				for chat, ids := range changed {
					d.broadcast(&ipc.Event{Kind: &ipc.Event_MessageStatusChanged{MessageStatusChanged: &ipc.MessageStatusChanged{
						AccountId: a.id, ChatJid: chat, MessageIds: ids, Status: status,
					}}})
				}
			case *events.Message:
				d.onMessage(a, e)
			case *events.FBMessage:
				if m := fromNewerTransport(e); m != nil {
					d.onMessage(a, m)
				} else {
					a.log.Warn("message not shown", "id", e.Info.ID, "transport", "newer")
				}
			case *events.DeleteForMe:
				d.onDeleteForMe(a, e)
			case *events.UndecryptableMessage:
				a.undecrypted.remember(e.Info.Chat.String(), e.Info.ID, e.Info.Timestamp)
				// WhatsApp does not send view-once media to linked devices,
				// only this notice; show that the message exists.
				if e.IsUnavailable && e.UnavailableType == events.UnavailableTypeViewOnce {
					d.onMessage(a, &events.Message{Info: e.Info, Message: &waE2E.Message{
						Conversation: proto.String(viewOncePlaceholder()),
					}})
				}
			}
		})
	}
	return d
}

func (d *daemon) serve(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				slog.Error("accept", "err", err)
			}
			return
		}
		if err := checkPeer(conn); err != nil {
			slog.Warn("refused connection", "err", err)
			conn.Close()
			continue
		}
		d.mu.Lock()
		d.conns[conn] = struct{}{}
		d.mu.Unlock()
		go d.handle(conn)
	}
}

func (d *daemon) handle(conn net.Conn) {
	defer func() {
		d.mu.Lock()
		delete(d.conns, conn)
		delete(d.active, conn)
		d.mu.Unlock()
		conn.Close()
	}()
	r := bufio.NewReader(conn)
	for {
		var req ipc.Request
		if err := protodelim.UnmarshalFrom(r, &req); err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				slog.Warn("read request", "err", err)
			}
			return
		}
		slog.Debug("request", "id", req.GetId(), "kind", fmt.Sprintf("%T", req.Kind))
		ev := d.reply(conn, &req) // Outside the lock: it may connect and trigger broadcasts.
		if ev == nil {
			continue // Answered later, from the goroutine doing the work.
		}
		if ev.GetChatChanged() != nil { // Marking a chat read answers with it.
			d.refreshTrayLater()
		}
		d.mu.Lock()
		err := write(conn, ev)
		d.mu.Unlock()
		if err != nil {
			slog.Warn("write event", "err", err)
			return
		}
		if _, quit := req.Kind.(*ipc.Request_Quit); quit && d.stop != nil {
			d.stop() // After the ack, so the UI knows it was heard.
			return
		}
	}
}

// broadcastExcept sends an event to every UI but one, which gets it as
// the reply to its request.
func (d *daemon) broadcastExcept(skip net.Conn, ev *ipc.Event) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for conn := range d.conns {
		if conn != skip {
			if err := write(conn, ev); err != nil {
				conn.Close()
			}
		}
	}
}

// broadcast sends an unsolicited event to every connected UI.
func (d *daemon) broadcast(ev *ipc.Event) {
	if ev.GetChatChanged() != nil {
		d.refreshTrayLater()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for conn := range d.conns {
		if err := write(conn, ev); err != nil {
			slog.Warn("broadcast", "err", err)
			conn.Close() // handle() notices and forgets it.
		}
	}
}

// write must be called with d.mu held.
func write(conn net.Conn, ev *ipc.Event) error {
	// A UI that stops reading must not block the daemon forever.
	conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := protodelim.MarshalTo(conn, ev)
	return err
}

// viewOncePlaceholder stands for view-once media, which only the phone gets.
func viewOncePlaceholder() string { return tr("[View once] Open it on your phone") }

// onMessage stores a message and tells the UIs and, if it is news, the user.
func (d *daemon) onMessage(a *account, e *events.Message) {
	ctx := context.Background()
	// A message sent again after failing to decrypt arrives stamped with the
	// time of the second delivery; it keeps the time of the first.
	if sent, ok := a.undecrypted.take(e.Info.Chat.String(), e.Info.ID); ok {
		e.Info.Timestamp = sent
	}
	if changed, isRevision, err := a.revision(ctx, e); isRevision {
		if err != nil {
			a.log.Error("change message", "id", e.Info.ID, "err", err)
		} else if changed != nil {
			d.broadcast(&ipc.Event{Kind: &ipc.Event_MessageChanged{MessageChanged: changed}})
			d.broadcastChat(ctx, a, changed.ChatJid)
		}
		return
	}
	if isEphemeralSetting(e.Message) {
		a.setDisappearing(ctx, e.Info.Chat.String(), e.Message.GetProtocolMessage().GetEphemeralExpiration())
		return
	}
	if changed := a.onReaction(ctx, e); changed != nil {
		d.broadcast(&ipc.Event{Kind: &ipc.Event_ReactionsChanged{ReactionsChanged: changed}})
		d.notifyReaction(ctx, a, e, changed)
		return
	}
	if changed, isPoll := a.onPollChange(ctx, e); isPoll {
		if changed != nil {
			d.broadcast(&ipc.Event{Kind: &ipc.Event_PollChanged{PollChanged: changed}})
		}
		return
	}
	msg, chat, err := a.saveMessage(ctx, e)
	if err != nil {
		a.log.Error("save message", "id", e.Info.ID, "err", err)
		return
	}
	if msg == nil {
		return
	}
	d.broadcast(&ipc.Event{Kind: &ipc.Event_MessageReceived{MessageReceived: msg}})
	d.broadcast(&ipc.Event{Kind: &ipc.Event_ChatChanged{ChatChanged: chat}})
	if a.isNews(msg) && !d.isActive(chatKey(a.id, chat.Jid)) && (!a.muted(ctx, e.Info.Chat) || a.passesMute(ctx, chat.Jid, e.Message)) {
		content, _ := ordinary(e.Message)
		if summary := sharedSummary(content); summary != "" {
			msg = proto.Clone(msg).(*ipc.Message)
			msg.Text = summary
		}
		d.notify.message(chat, msg)
	}
}

// notifyReaction tells the user about a reaction to one of their messages, as
// a message would be: not from the backlog, not in a chat on screen, and not
// in a muted one.
func (d *daemon) notifyReaction(ctx context.Context, a *account, e *events.Message, r *ipc.ReactionsChanged) {
	emoji := e.Message.GetReactionMessage().GetText()
	since := a.connectedAt.Load()
	if emoji == "" || e.Info.IsFromMe || since == 0 || e.Info.Timestamp.UnixMilli() < since {
		return
	}
	if d.isActive(chatKey(a.id, r.ChatJid)) || a.muted(ctx, e.Info.Chat) {
		return
	}
	target, err := a.message(ctx, r.ChatJid, r.MessageId)
	if err != nil || target == nil || !target.FromMe {
		return
	}
	chat, err := a.scanChat(ctx, a.db.QueryRowContext(ctx, chatQuery+` WHERE jid = ?`, r.ChatJid))
	if err != nil {
		return
	}
	who := a.contactName(ctx, e.Info.Sender)
	if who == "" {
		who = e.Info.PushName
	}
	if who == "" {
		who = tr("Someone")
	}
	d.notify.reaction(a.named(ctx, chat), target, who, emoji)
}

// onDeleteForMe removes a message the user deleted for themselves on the phone.
func (d *daemon) onDeleteForMe(a *account, e *events.DeleteForMe) {
	ctx := context.Background()
	chat := e.ChatJID.String()
	gone, err := a.removeMessage(ctx, chat, e.MessageID)
	if err != nil {
		a.log.Error("delete message", "id", e.MessageID, "err", err)
	}
	if !gone {
		return
	}
	d.broadcast(&ipc.Event{Kind: &ipc.Event_MessagesExpired{MessagesExpired: &ipc.MessagesExpired{
		AccountId: a.id, ChatJid: chat, MessageIds: []string{e.MessageID},
	}}})
	d.broadcastChat(ctx, a, chat)
}

// broadcastChat tells every UI how a chat is now, for its preview in the list.
func (d *daemon) broadcastChat(ctx context.Context, a *account, chatJID string) {
	if chat, err := a.scanChat(ctx, a.db.QueryRowContext(ctx, chatQuery+` WHERE jid = ?`, chatJID)); err == nil {
		d.broadcast(&ipc.Event{Kind: &ipc.Event_ChatChanged{ChatChanged: a.named(ctx, chat)}})
	}
}

func chatKey(accountID, chatJID string) string { return accountID + "/" + chatJID }

func (d *daemon) isActive(key string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, k := range d.active {
		if k == key {
			return true
		}
	}
	return false
}

func (d *daemon) reply(conn net.Conn, req *ipc.Request) *ipc.Event {
	ev := &ipc.Event{RequestId: req.GetId()}
	fail := func(err error) {
		ev.Kind = &ipc.Event_Error{Error: &ipc.Error{Message: err.Error()}}
	}
	switch k := req.Kind.(type) {
	case *ipc.Request_ListAccounts:
		list := &ipc.AccountList{}
		for _, a := range d.accounts {
			list.Accounts = append(list.Accounts, a.info())
		}
		ev.Kind = &ipc.Event_Accounts{Accounts: list}
	case *ipc.Request_ListChats:
		a := d.find(k.ListChats.GetAccountId())
		if a == nil {
			fail(errors.New("unknown account"))
		} else if chats, err := a.listChats(context.Background()); err != nil {
			fail(err)
		} else {
			ev.Kind = &ipc.Event_Chats{Chats: &ipc.ChatList{Chats: chats}}
		}
	case *ipc.Request_ListMessages:
		r := k.ListMessages
		a := d.find(r.GetAccountId())
		if a == nil {
			fail(errors.New("unknown account"))
		} else if msgs, err := a.listMessages(context.Background(), r.GetChatJid(), r.GetBeforeId(), r.GetFromId(), r.GetLimit()); err != nil {
			fail(err)
		} else {
			ev.Kind = &ipc.Event_Messages{Messages: &ipc.MessageList{Messages: msgs}}
		}
	case *ipc.Request_SearchMessages:
		r := k.SearchMessages
		if a := d.find(r.GetAccountId()); a == nil {
			fail(errors.New("unknown account"))
		} else if msgs, err := a.searchMessages(context.Background(), r.GetChatJid(), r.GetQuery()); err != nil {
			fail(err)
		} else {
			ev.Kind = &ipc.Event_Messages{Messages: &ipc.MessageList{Messages: msgs}}
		}
	case *ipc.Request_SendText:
		r := k.SendText
		a := d.find(r.GetAccountId())
		if a == nil {
			fail(errors.New("unknown account"))
			break
		}
		// Fetching a link preview takes a moment: reply when sent, in order,
		// without holding up the connection's other requests.
		a.sends <- func() {
			done := &ipc.Event{RequestId: req.GetId()}
			msg, chat, err := a.sendText(context.Background(), r.GetChatJid(), r.GetText(), r.GetReplyToId(), r.GetMentionedJids())
			if err != nil {
				done.Kind = &ipc.Event_Error{Error: &ipc.Error{Message: err.Error()}}
			} else {
				done.Kind = &ipc.Event_MessageReceived{MessageReceived: msg}
			}
			d.mu.Lock()
			if err := write(conn, done); err != nil {
				slog.Warn("write event", "err", err)
			}
			d.mu.Unlock()
			if chat != nil {
				// TODO: other connected UIs only learn about it through the chat update.
				d.broadcast(&ipc.Event{Kind: &ipc.Event_ChatChanged{ChatChanged: chat}})
			}
		}
		return nil
	case *ipc.Request_ForwardMessage:
		r := k.ForwardMessage
		a := d.find(r.GetAccountId())
		if a == nil {
			fail(errors.New("unknown account"))
			break
		}
		// Sending to several chats takes a while: reply when done, in order
		// with the other sends, without holding up the connection.
		a.sends <- func() {
			done := &ipc.Event{RequestId: req.GetId(), Kind: &ipc.Event_Ack{Ack: &ipc.Ack{}}}
			err := a.forwardAll(context.Background(), r.GetSourceChatJid(), r.GetMessageId(), r.GetChatJids(), func(msg *ipc.Message, chat *ipc.Chat) {
				d.broadcast(&ipc.Event{Kind: &ipc.Event_MessageReceived{MessageReceived: msg}})
				d.broadcast(&ipc.Event{Kind: &ipc.Event_ChatChanged{ChatChanged: chat}})
			})
			if err != nil {
				done.Kind = &ipc.Event_Error{Error: &ipc.Error{Message: err.Error()}}
			}
			d.mu.Lock()
			if err := write(conn, done); err != nil {
				slog.Warn("write event", "err", err)
			}
			d.mu.Unlock()
		}
		return nil
	case *ipc.Request_MarkRead:
		a := d.find(k.MarkRead.GetAccountId())
		if a == nil {
			fail(errors.New("unknown account"))
		} else if chat, err := a.markRead(context.Background(), k.MarkRead.GetChatJid()); err != nil {
			fail(err)
		} else {
			d.notify.dismiss(a.id, chat.Jid)
			ev.Kind = &ipc.Event_ChatChanged{ChatChanged: chat}
		}
	case *ipc.Request_SetActiveChat:
		r := k.SetActiveChat
		d.mu.Lock()
		if r.GetChatJid() == "" {
			delete(d.active, conn)
		} else {
			d.active[conn] = chatKey(r.GetAccountId(), r.GetChatJid())
		}
		d.mu.Unlock()
		ev.Kind = &ipc.Event_Ack{Ack: &ipc.Ack{}}
	case *ipc.Request_SendMedia:
		r := k.SendMedia
		a := d.find(r.GetAccountId())
		if a == nil {
			fail(errors.New("unknown account"))
			break
		}
		// Uploads can take long: reply when done, without holding up the
		// connection's other requests.
		go func() {
			done := &ipc.Event{RequestId: req.GetId()}
			msg, chat, err := a.sendMedia(context.Background(), r.GetChatJid(), r.GetPath(), mediaOptions{
				Caption: r.GetCaption(), Thumbnail: r.GetThumbnailPath(),
				AsSticker: r.GetAsSticker(), AsDocument: r.GetAsDocument(),
				VoiceNote: r.GetVoiceNote(), AsGif: r.GetAsGif(), Waveform: r.GetWaveform(),
				Sound: r.GetSoundPath(),
			})
			if err != nil {
				done.Kind = &ipc.Event_Error{Error: &ipc.Error{Message: err.Error()}}
			} else {
				done.Kind = &ipc.Event_MessageReceived{MessageReceived: msg}
			}
			d.mu.Lock()
			if err := write(conn, done); err != nil {
				slog.Warn("write event", "err", err)
			}
			d.mu.Unlock()
			if chat != nil {
				d.broadcast(&ipc.Event{Kind: &ipc.Event_ChatChanged{ChatChanged: chat}})
			}
		}()
		return nil
	case *ipc.Request_LoadOlder:
		r := k.LoadOlder
		if a := d.find(r.GetAccountId()); a == nil {
			fail(errors.New("unknown account"))
		} else if err := a.loadOlder(context.Background(), r.GetChatJid()); err != nil {
			fail(err)
		} else {
			ev.Kind = &ipc.Event_Ack{Ack: &ipc.Ack{}}
		}
	case *ipc.Request_React:
		r := k.React
		a := d.find(r.GetAccountId())
		if a == nil {
			fail(errors.New("unknown account"))
			break
		}
		d.queue(a, conn, req.GetId(), func(done *ipc.Event) {
			if changed, err := a.react(context.Background(), r.GetChatJid(), r.GetMessageId(), r.GetEmoji()); err != nil {
				done.Kind = failure(err)
			} else {
				done.Kind = &ipc.Event_ReactionsChanged{ReactionsChanged: changed}
				d.broadcastExcept(conn, &ipc.Event{Kind: done.Kind})
			}
		})
		return nil
	case *ipc.Request_EditMessage:
		r := k.EditMessage
		a := d.find(r.GetAccountId())
		if a == nil {
			fail(errors.New("unknown account"))
			break
		}
		d.queue(a, conn, req.GetId(), func(done *ipc.Event) {
			ctx := context.Background()
			if changed, err := a.editMessage(ctx, r.GetChatJid(), r.GetMessageId(), r.GetText(), r.GetMentionedJids()); err != nil {
				done.Kind = failure(err)
			} else {
				done.Kind = &ipc.Event_MessageChanged{MessageChanged: changed}
				d.broadcastExcept(conn, &ipc.Event{Kind: done.Kind})
				d.broadcastChat(ctx, a, changed.ChatJid)
			}
		})
		return nil
	case *ipc.Request_DeleteMessage:
		r := k.DeleteMessage
		a := d.find(r.GetAccountId())
		if a == nil {
			fail(errors.New("unknown account"))
			break
		}
		d.queue(a, conn, req.GetId(), func(done *ipc.Event) {
			ctx := context.Background()
			if r.GetForEveryone() {
				if changed, err := a.deleteForEveryone(ctx, r.GetChatJid(), r.GetMessageId()); err != nil {
					done.Kind = failure(err)
				} else {
					done.Kind = &ipc.Event_MessageChanged{MessageChanged: changed}
					d.broadcastExcept(conn, &ipc.Event{Kind: done.Kind})
					d.broadcastChat(ctx, a, changed.ChatJid)
				}
				return
			}
			if err := a.deleteForMe(ctx, r.GetChatJid(), r.GetMessageId()); err != nil {
				done.Kind = failure(err)
			} else {
				done.Kind = &ipc.Event_MessagesExpired{MessagesExpired: &ipc.MessagesExpired{
					AccountId: a.id, ChatJid: r.GetChatJid(), MessageIds: []string{r.GetMessageId()},
				}}
				d.broadcastExcept(conn, &ipc.Event{Kind: done.Kind})
				d.broadcastChat(ctx, a, r.GetChatJid())
			}
		})
		return nil
	case *ipc.Request_Quit:
		ev.Kind = &ipc.Event_Ack{Ack: &ipc.Ack{}}
	case *ipc.Request_GetSettings:
		ev.Kind = &ipc.Event_Settings{Settings: d.settings()}
	case *ipc.Request_SetSettings:
		if s, err := d.setSettings(k.SetSettings.GetSettings()); err != nil {
			fail(err)
		} else {
			ev.Kind = &ipc.Event_Settings{Settings: s}
		}
	case *ipc.Request_ListStickers:
		if a := d.find(k.ListStickers.GetAccountId()); a == nil {
			fail(errors.New("unknown account"))
		} else if stickers, err := a.listStickers(context.Background()); err != nil {
			fail(err)
		} else {
			ev.Kind = &ipc.Event_Stickers{Stickers: &ipc.StickerList{Stickers: stickers}}
		}
	case *ipc.Request_ListGifs:
		if a := d.find(k.ListGifs.GetAccountId()); a == nil {
			fail(errors.New("unknown account"))
		} else if gifs, err := a.listGifs(context.Background()); err != nil {
			fail(err)
		} else {
			ev.Kind = &ipc.Event_Gifs{Gifs: &ipc.GifList{Gifs: gifs}}
		}
	case *ipc.Request_SendGif:
		r := k.SendGif
		a := d.find(r.GetAccountId())
		if a == nil {
			fail(errors.New("unknown account"))
			break
		}
		d.queue(a, conn, req.GetId(), func(done *ipc.Event) {
			if msg, chat, err := a.sendGif(context.Background(), r.GetChatJid(), r.GetSourceChatJid(), r.GetSourceMessageId()); err != nil {
				done.Kind = failure(err)
			} else {
				done.Kind = &ipc.Event_MessageReceived{MessageReceived: msg}
				d.broadcast(&ipc.Event{Kind: &ipc.Event_ChatChanged{ChatChanged: chat}})
			}
		})
		return nil
	case *ipc.Request_ChooseOption:
		r := k.ChooseOption
		a := d.find(r.GetAccountId())
		if a == nil {
			fail(errors.New("unknown account"))
			break
		}
		d.queue(a, conn, req.GetId(), func(done *ipc.Event) {
			if msg, chat, err := a.chooseOption(context.Background(), r.GetChatJid(), r.GetMessageId(), r.GetOption()); err != nil {
				done.Kind = failure(err)
			} else {
				done.Kind = &ipc.Event_MessageReceived{MessageReceived: msg}
				d.broadcast(&ipc.Event{Kind: &ipc.Event_ChatChanged{ChatChanged: chat}})
			}
		})
		return nil
	case *ipc.Request_ListContacts:
		if a := d.find(k.ListContacts.GetAccountId()); a == nil {
			fail(errors.New("unknown account"))
		} else if people, err := a.listContacts(context.Background()); err != nil {
			fail(err)
		} else {
			ev.Kind = &ipc.Event_Contacts{Contacts: &ipc.ContactList{Contacts: people}}
		}
	case *ipc.Request_SendContacts:
		r := k.SendContacts
		a := d.find(r.GetAccountId())
		if a == nil {
			fail(errors.New("unknown account"))
			break
		}
		d.queue(a, conn, req.GetId(), func(done *ipc.Event) {
			if msg, chat, err := a.sendContacts(context.Background(), r.GetChatJid(), r.GetContactJids()); err != nil {
				done.Kind = failure(err)
			} else {
				done.Kind = &ipc.Event_MessageReceived{MessageReceived: msg}
				d.broadcast(&ipc.Event{Kind: &ipc.Event_ChatChanged{ChatChanged: chat}})
			}
		})
		return nil
	case *ipc.Request_SendLocation:
		r := k.SendLocation
		a := d.find(r.GetAccountId())
		if a == nil {
			fail(errors.New("unknown account"))
			break
		}
		d.queue(a, conn, req.GetId(), func(done *ipc.Event) {
			content, err := locationContent(r.GetLatitude(), r.GetLongitude(), r.GetName())
			if err != nil {
				done.Kind = failure(err)
				return
			}
			if msg, chat, err := a.send(context.Background(), r.GetChatJid(), content); err != nil {
				done.Kind = failure(err)
			} else {
				done.Kind = &ipc.Event_MessageReceived{MessageReceived: msg}
				d.broadcast(&ipc.Event{Kind: &ipc.Event_ChatChanged{ChatChanged: chat}})
			}
		})
		return nil
	case *ipc.Request_SendSticker:
		r := k.SendSticker
		a := d.find(r.GetAccountId())
		if a == nil {
			fail(errors.New("unknown account"))
			break
		}
		d.queue(a, conn, req.GetId(), func(done *ipc.Event) {
			if msg, chat, err := a.sendSticker(context.Background(), r.GetChatJid(), r.GetSourceChatJid(), r.GetSourceMessageId(), r.GetFavoriteId()); err != nil {
				done.Kind = failure(err)
			} else {
				done.Kind = &ipc.Event_MessageReceived{MessageReceived: msg}
				d.broadcast(&ipc.Event{Kind: &ipc.Event_ChatChanged{ChatChanged: chat}})
			}
		})
		return nil
	case *ipc.Request_ListParticipants:
		r := k.ListParticipants
		if a := d.find(r.GetAccountId()); a == nil {
			fail(errors.New("unknown account"))
		} else if people, err := a.listParticipants(context.Background(), r.GetChatJid()); err != nil {
			fail(err)
		} else {
			ev.Kind = &ipc.Event_Participants{Participants: &ipc.ParticipantList{ChatJid: r.GetChatJid(), Participants: people}}
		}
	case *ipc.Request_SetFavoriteSticker:
		r := k.SetFavoriteSticker
		if a := d.find(r.GetAccountId()); a == nil {
			fail(errors.New("unknown account"))
		} else if err := a.setFavorite(context.Background(), r.GetChatJid(), r.GetMessageId(), r.GetFavorite()); err != nil {
			fail(err)
		} else {
			ev.Kind = &ipc.Event_Ack{Ack: &ipc.Ack{}}
		}
	case *ipc.Request_UnlockChats:
		if a := d.find(k.UnlockChats.GetAccountId()); a == nil {
			fail(errors.New("unknown account"))
		} else if err := a.unlockChats(context.Background(), k.UnlockChats.GetSecretCode()); err != nil {
			// Slows guessing; the code is short and the hash is local.
			switch {
			case errors.Is(err, errWrongSecretCode):
				time.Sleep(time.Second)
				fail(errors.New(tr("Wrong secret code")))
			case errors.Is(err, errNoSecretCode):
				fail(errors.New(tr("Set a secret code for locked chats on your phone first")))
			default:
				fail(err)
			}
		} else {
			ev.Kind = &ipc.Event_Ack{Ack: &ipc.Ack{}}
		}
	case *ipc.Request_FetchAvatar:
		if a := d.find(k.FetchAvatar.GetAccountId()); a == nil {
			fail(errors.New("unknown account"))
		} else {
			d.fetchAvatar(a, k.FetchAvatar.GetChatJid())
			ev.Kind = &ipc.Event_Ack{Ack: &ipc.Ack{}}
		}
	case *ipc.Request_VotePoll:
		r := k.VotePoll
		a := d.find(r.GetAccountId())
		if a == nil {
			fail(errors.New("unknown account"))
			break
		}
		d.queue(a, conn, req.GetId(), func(done *ipc.Event) {
			if changed, err := a.vote(context.Background(), r.GetChatJid(), r.GetMessageId(), r.GetOption(), r.GetChosen()); err != nil {
				done.Kind = failure(err)
			} else {
				done.Kind = &ipc.Event_PollChanged{PollChanged: changed}
				d.broadcastExcept(conn, &ipc.Event{Kind: done.Kind})
			}
		})
		return nil
	case *ipc.Request_AddPollOption:
		r := k.AddPollOption
		a := d.find(r.GetAccountId())
		if a == nil {
			fail(errors.New("unknown account"))
			break
		}
		d.queue(a, conn, req.GetId(), func(done *ipc.Event) {
			if changed, err := a.sendPollOption(context.Background(), r.GetChatJid(), r.GetMessageId(), r.GetOption()); err != nil {
				done.Kind = failure(err)
			} else {
				done.Kind = &ipc.Event_PollChanged{PollChanged: changed}
				d.broadcastExcept(conn, &ipc.Event{Kind: done.Kind})
			}
		})
		return nil
	case *ipc.Request_SendPoll:
		r := k.SendPoll
		a := d.find(r.GetAccountId())
		if a == nil {
			fail(errors.New("unknown account"))
			break
		}
		d.queue(a, conn, req.GetId(), func(done *ipc.Event) {
			content, err := a.pollContent(r, time.Now())
			if err != nil {
				done.Kind = failure(err)
				return
			}
			if msg, chat, err := a.send(context.Background(), r.GetChatJid(), content); err != nil {
				done.Kind = failure(err)
			} else {
				done.Kind = &ipc.Event_MessageReceived{MessageReceived: msg}
				d.broadcast(&ipc.Event{Kind: &ipc.Event_ChatChanged{ChatChanged: chat}})
			}
		})
		return nil
	case *ipc.Request_ListVotes:
		r := k.ListVotes
		if a := d.find(r.GetAccountId()); a == nil {
			fail(errors.New("unknown account"))
		} else if votes, err := a.listVotes(context.Background(), r.GetChatJid(), r.GetMessageId()); err != nil {
			fail(err)
		} else {
			ev.Kind = &ipc.Event_PollVotes{PollVotes: votes}
		}
	case *ipc.Request_FetchMap:
		if a := d.find(k.FetchMap.GetAccountId()); a == nil {
			fail(errors.New("unknown account"))
		} else {
			d.fetchMap(a, k.FetchMap.GetLatitude(), k.FetchMap.GetLongitude())
			ev.Kind = &ipc.Event_Ack{Ack: &ipc.Ack{}}
		}
	case *ipc.Request_DownloadMedia:
		r := k.DownloadMedia
		if a := d.find(r.GetAccountId()); a == nil {
			fail(errors.New("unknown account"))
		} else {
			d.download(a, r.GetChatJid(), r.GetMessageId())
			ev.Kind = &ipc.Event_Ack{Ack: &ipc.Ack{}}
		}
	case *ipc.Request_LinkAccount:
		a := d.find(k.LinkAccount.GetAccountId())
		if a == nil {
			fail(errors.New("unknown account"))
		} else if err := d.link(a); err != nil {
			fail(err)
		} else {
			ev.Kind = &ipc.Event_AccountChanged{AccountChanged: a.info()}
		}
	default:
		fail(errors.New("not implemented"))
	}
	return ev
}

// queue runs work on the account's sends queue, after the sends ahead of it,
// and answers the request when it is done. A request that waits for the server
// thus does not hold up the connection's other requests, and messages go out
// in the order they were sent. work sets the reply's kind.
func (d *daemon) queue(a *account, conn net.Conn, id uint64, work func(done *ipc.Event)) {
	a.sends <- func() {
		done := &ipc.Event{RequestId: id}
		work(done)
		d.mu.Lock()
		if err := write(conn, done); err != nil {
			slog.Warn("write event", "err", err)
		}
		d.mu.Unlock()
	}
}

// failure is the reply to a request that failed.
func failure(err error) *ipc.Event_Error {
	return &ipc.Event_Error{Error: &ipc.Error{Message: err.Error()}}
}

func (d *daemon) find(id string) *account {
	for _, a := range d.accounts {
		if a.id == id {
			return a
		}
	}
	return nil
}
