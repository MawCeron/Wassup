package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/MawCeron/Wassup/daemon/ipc"
)

func TestNotificationText(t *testing.T) {
	group := &ipc.Chat{Name: "Family", IsGroup: true}
	msg := &ipc.Message{SenderName: "Ana", Text: "<b>see</b> & go"}

	title, body := notificationText(group, msg, false)
	if title != "Family" || body != "Ana: &lt;b&gt;see&lt;/b&gt; &amp; go" {
		t.Fatalf("got %q / %q", title, body)
	}
	photo := &ipc.Message{Text: "look", Media: &ipc.Media{Kind: ipc.MediaKind_MEDIA_KIND_IMAGE}}
	if _, body := notificationText(&ipc.Chat{Name: "Ana"}, photo, false); body != "Photo: look" {
		t.Fatalf("photo body: %q", body)
	}
	voice := &ipc.Message{Media: &ipc.Media{Kind: ipc.MediaKind_MEDIA_KIND_AUDIO, VoiceNote: true}}
	if _, body := notificationText(&ipc.Chat{Name: "Ana"}, voice, false); body != "Voice message" {
		t.Fatalf("voice note body: %q", body)
	}
	if _, body := notificationText(group, msg, true); body != "New message" {
		t.Fatalf("hidden content leaked: %q", body)
	}
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	if c, err := loadConfig(dir); err != nil || c.HideNotificationContent {
		t.Fatalf("missing file: %+v, %v", c, err)
	}
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"hide_notification_content": true}`)
	if c, err := loadConfig(dir); err != nil || !c.HideNotificationContent {
		t.Fatalf("valid file: %+v, %v", c, err)
	}
	write(`{"media_cache_mb": 200}`)
	if c, err := loadConfig(dir); err != nil || c.MediaCacheMB != 200 {
		t.Fatalf("cache size: %+v, %v", c, err)
	}
	write(`{"gpu_rendering": true}`)
	if _, err := loadConfig(dir); err != nil {
		t.Fatalf("the UI's option was rejected: %v", err)
	}
	write(`{"media_cache_mb": -1}`)
	if _, err := loadConfig(dir); err == nil {
		t.Fatal("accepted a negative cache size")
	}
	write(`{"hide_notification_contents": true}`)
	if _, err := loadConfig(dir); err == nil {
		t.Fatal("a misspelled option was silently ignored")
	}
}

// A connection the bus closed is replaced, instead of failing every
// notification until the daemon restarts.
func TestNotifierReconnects(t *testing.T) {
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		t.Skip("no session bus")
	}
	n := newNotifier(false)
	if n == nil {
		t.Skip("cannot connect to the session bus")
	}
	first, err := n.connection()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if conn, err := n.connection(); err == nil {
			conn.Close()
		}
	}()
	first.Close() // As godbus does when reading from the bus fails.
	second, err := n.connection()
	if err != nil {
		t.Fatal(err)
	}
	if second == first || !second.Connected() {
		t.Fatal("closed connection not replaced")
	}
	if err := second.BusObject().Call("org.freedesktop.DBus.Peer.Ping", 0).Err; err != nil {
		t.Fatal(err)
	}
}

func TestReactionText(t *testing.T) {
	chat := &ipc.Chat{Name: "Family", IsGroup: true}
	target := &ipc.Message{FromMe: true, Text: "see <you>"}
	title, body := reactionText(chat, target, "Ana & Co", "👍", false)
	if title != "Family" || body != "Ana &amp; Co reacted 👍 to: see &lt;you&gt;" {
		t.Fatalf("got %q / %q", title, body)
	}
	photo := &ipc.Message{FromMe: true, Media: &ipc.Media{Kind: ipc.MediaKind_MEDIA_KIND_IMAGE}}
	if _, body := reactionText(chat, photo, "Ana", "❤️", false); body != "Ana reacted ❤️ to: Photo" {
		t.Fatalf("photo body: %q", body)
	}
	if title, body := reactionText(chat, target, "Ana", "👍", true); title != "Family" || body != "New reaction" {
		t.Fatalf("hidden content leaked: %q / %q", title, body)
	}
	if title, body := reactionText(&ipc.Chat{Name: "Secret", Locked: true}, target, "Ana", "👍", false); title != "Wassup" || body != "New reaction" {
		t.Fatalf("locked chat leaked: %q / %q", title, body)
	}
}
