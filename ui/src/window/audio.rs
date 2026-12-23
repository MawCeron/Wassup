//! Playing audio and voice notes.

use super::*;
use gettextrs::gettext;

/// How many times a sticker's sound plays, as on the phone.
const SOUND_PLAYS: u32 = 3;

impl Window {
    /// Plays or pauses a message's audio, downloading it first if needed.
    pub(super) fn toggle_audio(self: &Rc<Self>, msg: &ipc::Message) {
        let Some(media) = &msg.media else { return };
        let current = self
            .player
            .borrow()
            .as_ref()
            .filter(|p| p.msg_id == msg.id)
            .map(|p| p.media.clone());
        if let Some(stream) = current {
            stream.set_playing(!stream.is_playing());
        } else if media.path.is_empty() {
            self.play_when_ready.borrow_mut().insert(msg.id.clone());
            self.request_media(msg);
        } else {
            self.start_audio(&msg.id, &media.path, 1);
        }
    }

    /// Plays the sound of a sticker, or stops it, downloading it if needed.
    pub(super) fn toggle_sound(self: &Rc<Self>, msg: &ipc::Message) {
        let Some(media) = &msg.media else { return };
        let playing = self.player.borrow().as_ref().map(|p| p.msg_id.clone());
        if playing.as_deref() == Some(msg.id.as_str()) {
            self.stop_audio();
        } else if std::path::Path::new(&media.sound_path).exists() {
            self.start_audio(&msg.id, &media.sound_path, SOUND_PLAYS);
        } else {
            self.play_when_ready.borrow_mut().insert(msg.id.clone());
            self.request_media(msg);
        }
    }

    /// Plays what was waiting for its download: an audio, or a sticker's sound.
    pub(super) fn play_ready(self: &Rc<Self>, ready: &ipc::MediaReady) {
        let sound = (0..self.messages.n_items())
            .filter_map(|i| self.messages.item(i).and_downcast::<glib::BoxedAnyObject>())
            .find_map(|item| {
                let m = item.borrow::<ipc::Message>();
                (m.id == ready.message_id).then(|| m.media.as_ref().map(|a| a.sound_path.clone()))
            })
            .flatten()
            .unwrap_or_default();
        if sound.is_empty() {
            self.start_audio(&ready.message_id, &ready.path, 1);
        } else if std::path::Path::new(&sound).exists() {
            self.start_audio(&ready.message_id, &sound, SOUND_PLAYS);
        } else {
            self.toast(&gettext("Couldn't download the file"));
        }
    }

    /// Plays a file for a message as many times as `plays`.
    fn start_audio(self: &Rc<Self>, msg_id: &str, path: &str, plays: u32) {
        self.stop_audio();
        let duration = (0..self.messages.n_items())
            .filter_map(|i| self.messages.item(i).and_downcast::<glib::BoxedAnyObject>())
            .find_map(|item| {
                let m = item.borrow::<ipc::Message>();
                (m.id == msg_id).then(|| m.media.as_ref().map_or(0, |a| a.duration_seconds))
            })
            .unwrap_or(0);
        let media = gtk::MediaFile::for_filename(path);
        let ui = Rc::downgrade(self);
        let refresh = {
            let ui = ui.clone();
            move || {
                if let Some(ui) = ui.upgrade() {
                    ui.show_audio_state();
                }
            }
        };
        // A sticker starts over with its sound each time, to go along with it.
        let together = Rc::new(Cell::new(plays == 1));
        media.connect_timestamp_notify({
            let (refresh, together) = (refresh.clone(), together.clone());
            let (ui, id) = (ui.clone(), msg_id.to_owned());
            move |stream| {
                refresh();
                if !together.get()
                    && (1..500_000).contains(&stream.timestamp())
                    && let Some(ui) = ui.upgrade()
                {
                    together.set(true);
                    ui.restart_sticker(&id);
                }
            }
        });
        media.connect_playing_notify(move |_| refresh());
        let left = Cell::new(plays);
        media.connect_ended_notify(move |stream| {
            let Some(ui) = ui.upgrade().filter(|_| stream.is_ended()) else {
                return;
            };
            left.set(left.get().saturating_sub(1));
            if left.get() > 0 {
                together.set(false);
                stream.seek(0);
                stream.play();
            } else {
                ui.stop_audio();
            }
        });
        // A plain closure, not glib::clone!, so xgettext finds the message.
        let weak = Rc::downgrade(self);
        media.connect_error_notify(move |stream| {
            if let (Some(ui), Some(e)) = (weak.upgrade(), stream.error()) {
                // TRANSLATORS: {} is the reason, from GStreamer.
                ui.toast(&gettext("Couldn't play the audio: {}").replace("{}", &e.to_string()));
                ui.stop_audio();
            }
        });
        media.play();
        self.player.replace(Some(Player {
            msg_id: msg_id.to_owned(),
            duration,
            media,
        }));
        self.show_audio_state();
    }

    /// Plays the animation of a sticker from its start, if it is on screen.
    fn restart_sticker(&self, msg_id: &str) {
        let picture = self
            .rows
            .borrow()
            .get(msg_id)
            .and_then(|r| r.picture.upgrade());
        let path = (0..self.messages.n_items())
            .filter_map(|i| self.messages.item(i).and_downcast::<glib::BoxedAnyObject>())
            .find_map(|item| {
                let m = item.borrow::<ipc::Message>();
                (m.id == msg_id).then(|| m.media.as_ref().map(|a| a.path.clone()))
            })
            .flatten();
        if let (Some(picture), Some(path)) = (picture, path) {
            animation::play(&picture, &path, still_shows(&self.rows, msg_id));
        }
    }

    /// Frees the player; its row goes back to the start.
    pub(super) fn stop_audio(&self) {
        let Some(player) = self.player.take() else {
            return;
        };
        player.media.pause();
        let (row, sound) = self.audio_widgets(&player.msg_id);
        if let Some(row) = row {
            show_audio(&row, player.duration, None);
        }
        if let Some(sound) = sound {
            show_sound(&sound, false);
        }
    }

    /// The name and the picture to show for whoever sent a message: the user's
    /// own for their messages, and otherwise the chat of the sender, which in a
    /// private chat is the chat itself. The path is empty when there is none.
    pub(super) fn sender_picture(&self, msg: &ipc::Message) -> (String, String) {
        if msg.from_me {
            let account = self.account.borrow();
            return account
                .as_ref()
                .map(|a| (a.push_name.clone(), a.avatar_path.clone()))
                .unwrap_or_default();
        }
        let chat = (0..self.chats.n_items())
            .filter_map(|i| self.chat_at(i))
            .map(|c| c.borrow::<ipc::Chat>().clone())
            .find(|c| c.jid == msg.sender_jid || (!c.is_group && c.jid == msg.chat_jid));
        match chat {
            Some(chat) => (chat_title(&chat), chat.avatar_path),
            None => (msg.sender_name.clone(), String::new()),
        }
    }

    /// Jumps to a point of the playing message, from 0 to 1 of its length.
    pub(super) fn seek_audio_fraction(&self, msg_id: &str, fraction: f64) {
        if let Some(player) = self.player.borrow().as_ref().filter(|p| p.msg_id == msg_id) {
            let total = player.media.duration();
            player.media.seek((total as f64 * fraction) as i64);
        }
    }

    pub(super) fn seek_audio(&self, msg_id: &str, seconds: f64) {
        if let Some(player) = self.player.borrow().as_ref().filter(|p| p.msg_id == msg_id) {
            player.media.seek((seconds * 1_000_000.0) as i64);
        }
    }

    /// Updates the playing message's row, if it is on screen.
    pub(super) fn show_audio_state(&self) {
        let player = self.player.borrow();
        let Some(player) = player.as_ref() else {
            return;
        };
        let (row, sound) = self.audio_widgets(&player.msg_id);
        if let Some(row) = row {
            show_audio(&row, player.duration, Some(&player.media));
        }
        if let Some(sound) = sound {
            show_sound(&sound, true);
        }
    }

    /// The audio row and the sound button of a message, if it is on screen.
    fn audio_widgets(&self, msg_id: &str) -> (Option<gtk::Box>, Option<gtk::Button>) {
        let rows = self.rows.borrow();
        let row = rows.get(msg_id);
        (
            row.and_then(|r| r.audio.upgrade()),
            row.and_then(|r| r.sound.upgrade()),
        )
    }
}

/// Shows on a sticker's sound button what pressing it does.
pub(super) fn show_sound(button: &gtk::Button, playing: bool) {
    let (icon, label) = if playing {
        ("wassup-pause-symbolic", gettext("Stop"))
    } else {
        ("wassup-sound-symbolic", gettext("Play Sound"))
    };
    // Called many times a second while it plays.
    if button.icon_name().as_deref() != Some(icon) {
        button.set_icon_name(icon);
        button.set_tooltip_text(Some(&label));
    }
}

/// Draws an audio row: play or pause, how far it got, and the time.
pub(super) fn show_audio(row: &gtk::Box, duration: u32, playing: Option<&gtk::MediaFile>) {
    let (_, play, track) = audio_parts(row).unwrap();
    let stack = track.first_child().and_downcast::<gtk::Stack>().unwrap();
    let progress = stack
        .child_by_name("scale")
        .and_downcast::<gtk::Scale>()
        .unwrap();
    let length = stack.next_sibling().and_downcast::<gtk::Label>().unwrap();
    let total = match playing.map(|m| m.duration()) {
        Some(us) if us > 0 => us as f64 / 1e6,
        _ => f64::from(duration.max(1)),
    };
    let at = playing.map_or(0.0, |m| m.timestamp() as f64 / 1e6);
    let running = playing.is_some_and(|m| m.is_playing());
    play.set_icon_name(if running {
        "wassup-pause-symbolic"
    } else {
        "wassup-play-symbolic"
    });
    play.set_tooltip_text(Some(&if running {
        gettext("Pause")
    } else {
        gettext("Play")
    }));
    progress.set_range(0.0, total);
    progress.set_value(at);
    if let Some(wave) = wave_of(row) {
        set_played(&wave, at / total);
    }
    length.set_label(&clock(if playing.is_some() {
        at
    } else {
        f64::from(duration)
    }));
}

/// The sender's picture, the play button and the slider or waveform with the
/// time, of an audio row; the picture moves from one end to the other.
fn audio_parts(row: &gtk::Box) -> Option<(gtk::Overlay, gtk::Button, gtk::Box)> {
    let (mut avatar, mut play, mut track) = (None, None, None);
    let mut child = row.first_child();
    while let Some(widget) = child {
        child = widget.next_sibling();
        match widget.downcast::<gtk::Overlay>() {
            Ok(overlay) => avatar = Some(overlay),
            Err(widget) => match widget.downcast::<gtk::Button>() {
                Ok(button) => play = Some(button),
                Err(widget) => track = widget.downcast::<gtk::Box>().ok(),
            },
        }
    }
    Some((avatar?, play?, track?))
}

/// Shows who sent a voice note on its row, as WhatsApp does: on the right of
/// a note that arrived and on the left of one the user sent. Audio that is
/// not a voice note has no picture.
pub(super) fn show_voice_avatar(row: &gtk::Box, ui: Option<Rc<Window>>, msg: &ipc::Message) {
    let Some((overlay, _, track)) = audio_parts(row) else {
        return;
    };
    let voice = msg.media.as_ref().is_some_and(|m| m.voice_note);
    overlay.set_visible(voice);
    let (Some(ui), true) = (ui, voice) else {
        return;
    };
    if msg.from_me {
        row.reorder_child_after(&overlay, None::<&gtk::Widget>);
    } else {
        row.reorder_child_after(&overlay, Some(&track));
    }
    let Some(avatar) = overlay.child().and_downcast::<adw::Avatar>() else {
        return;
    };
    let (name, path) = ui.sender_picture(msg);
    avatar.set_custom_image(None::<&gdk::Paintable>);
    avatar.set_text(Some(&name));
    avatar.set_show_initials(!name.is_empty());
    avatar.set_icon_name(Some("avatar-default-symbolic"));
    overlay.set_widget_name(&msg.id);
    if !path.is_empty() {
        let (weak, id) = (overlay.downgrade(), msg.id.clone());
        show_avatar(&avatar, &path, move || {
            weak.upgrade().is_some_and(|o| o.widget_name() == id)
        });
    }
}

/// The waveform of an audio row.
fn wave_of(row: &gtk::Box) -> Option<gtk::DrawingArea> {
    audio_parts(row)?
        .2
        .first_child()
        .and_downcast::<gtk::Stack>()?
        .child_by_name("wave")
        .and_downcast::<gtk::DrawingArea>()
}

/// Shows a voice note's waveform if it has one, and the plain slider if not.
pub(super) fn show_waveform(row: &gtk::Box, media: &ipc::Media) {
    let Some(wave) = wave_of(row) else { return };
    let has = media.voice_note && !media.waveform.is_empty();
    if has {
        set_waveform(&wave, &media.waveform);
    }
    if let Some(stack) = wave.parent().and_downcast::<gtk::Stack>() {
        stack.set_visible_child_name(if has { "wave" } else { "scale" });
    }
}

/// "m:ss", the way chat apps show audio lengths.
pub(super) fn clock(seconds: f64) -> String {
    let s = seconds.max(0.0) as u64;
    format!("{}:{:02}", s / 60, s % 60)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn audio_clock() {
        assert_eq!(clock(0.0), "0:00");
        assert_eq!(clock(7.9), "0:07");
        assert_eq!(clock(125.0), "2:05");
    }
}
