package main

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/MawCeron/Wassup/daemon/ipc"
	"github.com/godbus/dbus/v5"
)

// appID matches the UI's application id, so the desktop groups both.
const appID = "io.github.MawCeron.Wassup"

type config struct {
	// Notifications say who wrote but not what, for screens others can see.
	HideNotificationContent bool `json:"hide_notification_content"`
	// Size of the media cache in MB; 0 means the default.
	MediaCacheMB int `json:"media_cache_mb"`
	// Read by the UI: draw with the GPU instead of in software. Declared
	// here so the daemon's strict parsing accepts it.
	GPURendering bool `json:"gpu_rendering"`
	// Language code such as "es"; empty follows the system.
	Language string `json:"language"`
	// The tray icon is on unless turned off, as it only shows where the
	// desktop has a tray.
	HideTrayIcon bool `json:"hide_tray_icon"`
	// Sent links go with a preview of the page unless turned off: fetching
	// it visits the site, as the phone does.
	NoLinkPreviews bool `json:"no_link_previews"`
	// Read by the UI: "" for the doodles, "plain", or "picture".
	ChatBackground string `json:"chat_background"`
	// Read by the UI: open places in Google Maps instead of OpenStreetMap.
	// Left out when off, as older versions reject what they do not know.
	GoogleMaps bool `json:"google_maps,omitempty"`
	// Places show a map unless turned off: fetching it tells OpenStreetMap
	// which area it is. Left out like the one above.
	NoMaps bool `json:"no_maps,omitempty"`
}

// languageCode is what a language setting may look like. It becomes part
// of a file path, so nothing else is accepted.
var languageCode = regexp.MustCompile(`^([a-z]{2,3}(_[A-Z]{2})?)?$`)

// loadConfig reads configDir/config.json; a missing file means defaults.
// Anything it cannot read exactly is an error rather than a silent default,
// since a misspelled privacy option must not quietly turn itself off.
func loadConfig(configDir string) (config, error) {
	var c config
	f, err := os.Open(filepath.Join(configDir, "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	} else if err != nil {
		return c, err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return c, errors.New(f.Name() + ": " + err.Error())
	}
	if err := c.validate(); err != nil {
		return c, errors.New(f.Name() + ": " + err.Error())
	}
	return c, nil
}

func (c config) validate() error {
	if c.MediaCacheMB < 0 {
		return errors.New("media_cache_mb cannot be negative")
	}
	if !languageCode.MatchString(c.Language) {
		return errors.New("language must be a code such as es or pt_BR")
	}
	switch c.ChatBackground {
	case "", "plain", "picture":
	default:
		return errors.New(`chat_background must be "", "plain" or "picture"`)
	}
	return nil
}

// saveConfig replaces configDir/config.json in one step, so the daemon
// never reads half a file.
func saveConfig(configDir string, c config) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(configDir, ".config-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(configDir, "config.json"))
}

// notifier shows desktop notifications through org.freedesktop.Notifications.
// A nil notifier does nothing, so the daemon still runs without a session bus.
type notifier struct {
	hideContent atomic.Bool
	notifyMu    sync.Mutex // One Notify at a time, so each replaces the last.
	mu          sync.Mutex
	conn        *dbus.Conn        // Opened again when the bus closes it.
	ids         map[string]uint32 // Shown notification per chat, replaced by the next one.
	tokens      map[uint32]string // Activation token sent just before a click.
}

func newNotifier(hideContent bool) *notifier {
	n := &notifier{ids: map[string]uint32{}, tokens: map[uint32]string{}}
	n.hideContent.Store(hideContent)
	if _, err := n.connection(); err != nil {
		slog.Warn("notifications disabled: no session bus", "err", err)
		return nil
	}
	return n
}

// connection returns the session bus connection, opening a new one when
// the last one was closed: godbus closes it for good when reading from the
// bus fails, and every call after that fails too.
func (n *notifier) connection() (*dbus.Conn, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.conn != nil && n.conn.Connected() {
		return n.conn, nil
	}
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, err
	}
	if n.conn != nil {
		slog.Info("session bus connection opened again")
		n.conn.Close()
	}
	n.conn = conn
	err = conn.AddMatchSignal(
		dbus.WithMatchObjectPath("/org/freedesktop/Notifications"),
		dbus.WithMatchInterface("org.freedesktop.Notifications"),
	)
	if err != nil {
		slog.Warn("notification clicks disabled", "err", err)
		return conn, nil
	}
	// Closed along with the connection, which ends listen.
	signals := make(chan *dbus.Signal, 16)
	conn.Signal(signals)
	go n.listen(signals)
	return conn, nil
}

// call calls a method of the notification server, once more on a new
// connection if the bus closed the one it had.
func (n *notifier) call(method string, args ...any) *dbus.Call {
	var call *dbus.Call
	for range 2 {
		conn, err := n.connection()
		if err != nil {
			return &dbus.Call{Err: err}
		}
		bus := conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications")
		call = bus.Call("org.freedesktop.Notifications."+method, 0, args...)
		if !errors.Is(call.Err, dbus.ErrClosed) {
			break
		}
	}
	return call
}

// listen opens the chat of a clicked notification in the UI.
func (n *notifier) listen(signals <-chan *dbus.Signal) {
	for sig := range signals {
		if len(sig.Body) < 2 {
			continue
		}
		id, _ := sig.Body[0].(uint32)
		text, _ := sig.Body[1].(string)
		switch sig.Name {
		case "org.freedesktop.Notifications.ActivationToken":
			n.mu.Lock()
			n.tokens[id] = text
			n.mu.Unlock()
		case "org.freedesktop.Notifications.ActionInvoked":
			n.mu.Lock()
			token := n.tokens[id]
			delete(n.tokens, id)
			key := ""
			for k, shown := range n.ids {
				if shown == id {
					key = k
				}
			}
			n.mu.Unlock()
			if account, chat, ok := strings.Cut(key, "/"); ok && text == "default" {
				n.openChat(account, chat, token)
			}
		}
	}
}

// openChat asks the UI to show a chat, starting it through D-Bus
// activation when it is not running.
func (n *notifier) openChat(account, chat, token string) {
	platform := map[string]dbus.Variant{}
	if token != "" {
		// Lets the compositor raise the window on Wayland.
		platform["activation-token"] = dbus.MakeVariant(token)
	}
	param := dbus.MakeVariant(struct{ Account, Chat string }{account, chat})
	conn, err := n.connection()
	if err != nil {
		slog.Warn("open chat in UI", "err", err)
		return
	}
	ui := conn.Object(appID, dbus.ObjectPath("/"+strings.ReplaceAll(appID, ".", "/")))
	err = ui.Call("org.freedesktop.Application.ActivateAction", 0,
		"open-chat", []dbus.Variant{param}, platform).Err
	if err != nil {
		slog.Warn("open chat in UI", "err", err)
	}
}

// notificationText builds the title and body for a received message.
func notificationText(chat *ipc.Chat, msg *ipc.Message, hideContent bool) (title, body string) {
	if chat.Locked {
		// Locking a chat on the phone hides who wrote and what.
		return "Wassup", tr("New message")
	}
	title = chat.Name
	if title == "" {
		title = tr("New message")
	}
	body = withMentionNames(msg.Text, msg.Mentions)
	if kind := msg.GetMedia().GetKind(); kind != ipc.MediaKind_MEDIA_KIND_UNSPECIFIED {
		label := map[ipc.MediaKind]string{
			ipc.MediaKind_MEDIA_KIND_IMAGE:    tr("Photo"),
			ipc.MediaKind_MEDIA_KIND_STICKER:  tr("Sticker"),
			ipc.MediaKind_MEDIA_KIND_DOCUMENT: tr("Document"),
			ipc.MediaKind_MEDIA_KIND_AUDIO:    tr("Audio"),
			ipc.MediaKind_MEDIA_KIND_VIDEO:    tr("Video"),
		}[kind]
		if msg.GetMedia().GetVoiceNote() {
			label = tr("Voice message")
		}
		if body == "" {
			body = msg.GetMedia().GetFileName()
		}
		if body == "" {
			body = label
		} else {
			body = label + ": " + body
		}
	}
	if hideContent {
		body = tr("New message")
	} else if chat.IsGroup && msg.SenderName != "" {
		body = msg.SenderName + ": " + body
	}
	// The body may be read as markup; message text must stay plain text.
	return title, strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(body)
}

// reactionText builds the title and body for a reaction to one of the user's
// messages, which is the target.
func reactionText(chat *ipc.Chat, target *ipc.Message, who, emoji string, hideContent bool) (title, body string) {
	if chat.Locked {
		return "Wassup", tr("New reaction")
	}
	title = chat.Name
	if title == "" {
		title = tr("New reaction")
	}
	if hideContent {
		return title, tr("New reaction")
	}
	_, preview := notificationText(chat, target, false) // Already safe as markup.
	escape := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	// TRANSLATORS: {name} is who reacted, {emoji} the reaction and {text} the
	// message it was to, or Photo, Sticker and the like for one without text.
	return title, strings.NewReplacer("{name}", escape.Replace(who), "{emoji}", emoji, "{text}", preview).
		Replace(tr("{name} reacted {emoji} to: {text}"))
}

func (n *notifier) message(chat *ipc.Chat, msg *ipc.Message) {
	if n == nil {
		return
	}
	title, body := notificationText(chat, msg, n.hideContent.Load())
	n.show(msg.AccountId, chat.Jid, title, body)
}

// reaction notifies about someone's reaction to a message of the user.
func (n *notifier) reaction(chat *ipc.Chat, target *ipc.Message, who, emoji string) {
	if n == nil {
		return
	}
	title, body := reactionText(chat, target, who, emoji, n.hideContent.Load())
	n.show(target.AccountId, chat.Jid, title, body)
}

// show posts a chat's notification, in place of the one it already has.
func (n *notifier) show(accountID, chatJID, title, body string) {
	key := chatKey(accountID, chatJID)
	hints := map[string]dbus.Variant{
		"desktop-entry": dbus.MakeVariant(appID),
		"category":      dbus.MakeVariant("im.received"),
	}
	n.notifyMu.Lock()
	defer n.notifyMu.Unlock()
	n.mu.Lock()
	replaces := n.ids[key]
	n.mu.Unlock()
	var id uint32
	err := n.call("Notify", "Wassup", replaces, "", title, body,
		[]string{"default", "Open"}, hints, int32(-1)).Store(&id)
	if err != nil {
		slog.Warn("notify", "err", err)
		return
	}
	n.mu.Lock()
	n.ids[key] = id
	n.mu.Unlock()
}

// dismiss withdraws a chat's notification once the chat has been read.
func (n *notifier) dismiss(accountID, chatJID string) {
	if n == nil {
		return
	}
	key := chatKey(accountID, chatJID)
	n.mu.Lock()
	id, ok := n.ids[key]
	delete(n.ids, key)
	n.mu.Unlock()
	if ok {
		n.call("CloseNotification", id)
	}
}
