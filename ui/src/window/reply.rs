//! Replying to messages and reacting to them.

use super::*;
use gettextrs::gettext;

/// The reactions offered in a message's menu, as in WhatsApp.
const QUICK_REACTIONS: [&str; 6] = ["👍", "❤️", "😂", "😮", "😢", "🙏"];

/// The bar above the composer while writing a reply.
pub(super) struct ReplyBar {
    pub(super) revealer: gtk::Revealer,
    name: gtk::Label,
    icon: gtk::Image,
    text: gtk::Label,
    close: gtk::Button,
    /// Id of the message being replied to.
    pub(super) target: RefCell<Option<String>>,
    /// Id and text of the message being edited; the bar then serves for that.
    pub(super) editing: RefCell<Option<(String, String)>>,
}

impl ReplyBar {
    pub(super) fn new() -> Self {
        let name = gtk::Label::builder()
            .xalign(0.0)
            .ellipsize(gtk::pango::EllipsizeMode::End)
            .css_classes(["caption-heading", "accent"])
            .build();
        let text = gtk::Label::builder()
            .xalign(0.0)
            .ellipsize(gtk::pango::EllipsizeMode::End)
            .css_classes(["caption"])
            .build();
        // The kind of attachment being replied to, before its text.
        let icon = gtk::Image::builder()
            .valign(gtk::Align::Center)
            .css_classes(["dim-label"])
            .visible(false)
            .build();
        let text_row = gtk::Box::builder().spacing(4).build();
        text_row.append(&icon);
        text_row.append(&text);
        let labels = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .spacing(2)
            .hexpand(true)
            .css_classes(["quote"])
            .build();
        labels.append(&name);
        labels.append(&text_row);
        let close = gtk::Button::builder()
            .icon_name("wassup-close-symbolic")
            .tooltip_text(gettext("Cancel Reply"))
            .valign(gtk::Align::Center)
            .css_classes(["circular", "flat"])
            .build();
        let bar = gtk::Box::builder()
            .spacing(6)
            .margin_top(6)
            .margin_start(12)
            .margin_end(12)
            .build();
        bar.append(&labels);
        bar.append(&close);
        let revealer = gtk::Revealer::builder()
            .transition_type(gtk::RevealerTransitionType::SlideUp)
            .child(&bar)
            .build();
        Self {
            revealer,
            name,
            icon,
            text,
            close,
            target: RefCell::default(),
            editing: RefCell::default(),
        }
    }
}

impl Window {
    pub(super) fn connect_reply_bar(self: &Rc<Self>) {
        self.reply.close.connect_clicked(glib::clone!(
            #[weak(rename_to = ui)]
            self,
            move |_| {
                ui.cancel_reply();
                ui.composer.grab_focus();
            }
        ));
    }

    /// Shows the message being replied to above the composer.
    pub(super) fn start_reply(&self, msg: &ipc::Message) {
        self.cancel_reply();
        self.reply
            .close
            .set_tooltip_text(Some(&gettext("Cancel Reply")));
        self.reply.target.replace(Some(msg.id.clone()));
        self.reply.name.set_label(&sender_label(msg));
        self.reply.text.set_label(&summary(msg));
        match msg.media.as_ref() {
            Some(m) => show_kind_icon(&self.reply.icon, m.kind()),
            None => self.reply.icon.set_visible(false),
        }
        self.reply.revealer.set_reveal_child(true);
        self.composer.grab_focus();
    }

    /// Puts a sent message in the composer to change its text.
    pub(super) fn start_edit(&self, msg: &ipc::Message) {
        self.cancel_reply();
        self.reply
            .editing
            .replace(Some((msg.id.clone(), msg.text.clone())));
        self.reply.name.set_label(&gettext("Edit Message"));
        self.reply.text.set_label(&summary(msg));
        self.reply.icon.set_visible(false);
        self.reply
            .close
            .set_tooltip_text(Some(&gettext("Cancel Edit")));
        self.reply.revealer.set_reveal_child(true);
        let buffer = self.composer.buffer();
        buffer.set_text(&msg.text);
        buffer.place_cursor(&buffer.end_iter());
        self.composer.grab_focus();
    }

    /// Drops the reply or the edit being written, if any; says whether there
    /// was one. An edit takes its text out of the composer with it.
    pub(super) fn cancel_reply(&self) -> bool {
        self.reply.revealer.set_reveal_child(false);
        let reply = self.reply.target.take().is_some();
        let editing = self.reply.editing.take().is_some();
        if editing {
            self.composer.buffer().set_text("");
        }
        reply || editing
    }

    /// The menu of a message: quick reactions and Reply. `at` is where the
    /// click was, in the bubble's coordinates.
    pub(super) fn message_menu(
        self: &Rc<Self>,
        bubble: &gtk::Widget,
        msg: &ipc::Message,
        at: (f64, f64),
    ) {
        let reactions = gtk::Box::new(gtk::Orientation::Horizontal, 2);
        let popover = gtk::Popover::builder().has_arrow(true).build();
        for emoji in QUICK_REACTIONS {
            let mine = msg.reactions.iter().any(|r| r.mine && r.emoji == emoji);
            let button = gtk::Button::builder()
                .label(emoji)
                .css_classes(if mine {
                    ["flat", "circular", "reaction-mine"]
                } else {
                    ["flat", "circular", "reaction"]
                })
                .build();
            // TRANSLATORS: {} is an emoji.
            button.set_tooltip_text(Some(&gettext("React with {}").replace("{}", emoji)));
            button.connect_clicked(glib::clone!(
                #[weak(rename_to = ui)]
                self,
                #[weak]
                popover,
                #[strong]
                msg,
                move |_| {
                    popover.popdown();
                    // Choosing one's own reaction again takes it back.
                    ui.react(&msg, if mine { "" } else { emoji });
                }
            ));
            reactions.append(&button);
        }
        // Any other emoji, from GTK's picker, built when first opened as the
        // composer's is.
        let more = gtk::MenuButton::builder()
            .icon_name("wassup-react-symbolic")
            .tooltip_text(gettext("More Reactions"))
            .css_classes(["flat", "circular"])
            .build();
        more.set_create_popup_func(glib::clone!(
            #[weak(rename_to = ui)]
            self,
            #[weak]
            popover,
            #[strong]
            msg,
            move |button| {
                let chooser = gtk::EmojiChooser::new();
                set_emoji_columns(chooser.upcast_ref(), EMOJI_COLUMNS);
                chooser.connect_emoji_picked(glib::clone!(
                    #[weak]
                    ui,
                    #[weak]
                    popover,
                    #[strong]
                    msg,
                    move |_, emoji| {
                        popover.popdown();
                        let mine = msg.reactions.iter().any(|r| r.mine && r.emoji == emoji);
                        ui.react(&msg, if mine { "" } else { emoji });
                    }
                ));
                button.set_popover(Some(&chooser));
            }
        ));
        reactions.append(&more);
        let reply = gtk::Button::builder()
            .child(
                &adw::ButtonContent::builder()
                    .icon_name("wassup-reply-symbolic")
                    .label(gettext("Reply"))
                    .halign(gtk::Align::Start)
                    .build(),
            )
            .css_classes(["flat"])
            .build();
        reply.connect_clicked(glib::clone!(
            #[weak(rename_to = ui)]
            self,
            #[weak]
            popover,
            #[strong]
            msg,
            move |_| {
                popover.popdown();
                ui.start_reply(&msg);
            }
        ));
        let content = gtk::Box::new(gtk::Orientation::Vertical, 6);
        content.append(&reactions);
        content.append(&gtk::Separator::new(gtk::Orientation::Horizontal));
        content.append(&reply);
        if !msg.deleted && !msg.text.is_empty() {
            let copy = gtk::Button::builder()
                .child(
                    &adw::ButtonContent::builder()
                        .icon_name("wassup-copy-symbolic")
                        .label(gettext("Copy"))
                        .halign(gtk::Align::Start)
                        .build(),
                )
                .css_classes(["flat"])
                .build();
            copy.connect_clicked(glib::clone!(
                #[weak(rename_to = ui)]
                self,
                #[weak]
                popover,
                #[strong]
                msg,
                move |_| {
                    popover.popdown();
                    ui.window
                        .clipboard()
                        .set_text(&message_plain(&msg.text, &msg.mentions));
                }
            ));
            content.append(&copy);
        }
        if !msg.deleted && (!msg.text.is_empty() || msg.media.is_some()) {
            let forward = gtk::Button::builder()
                .child(
                    &adw::ButtonContent::builder()
                        .icon_name("wassup-forward-symbolic")
                        .label(gettext("Forward"))
                        .halign(gtk::Align::Start)
                        .build(),
                )
                .css_classes(["flat"])
                .build();
            forward.connect_clicked(glib::clone!(
                #[weak(rename_to = ui)]
                self,
                #[weak]
                popover,
                #[strong]
                msg,
                move |_| {
                    popover.popdown();
                    ui.ask_forward(&msg);
                }
            ));
            content.append(&forward);
        }
        if savable(msg) {
            let download = gtk::Button::builder()
                .child(
                    &adw::ButtonContent::builder()
                        .icon_name("wassup-download-symbolic")
                        .label(gettext("Download"))
                        .halign(gtk::Align::Start)
                        .build(),
                )
                .css_classes(["flat"])
                .build();
            download.connect_clicked(glib::clone!(
                #[weak(rename_to = ui)]
                self,
                #[weak]
                popover,
                #[strong]
                msg,
                move |_| {
                    popover.popdown();
                    ui.download_media(&msg);
                }
            ));
            content.append(&download);
        }
        if can_edit(msg) {
            let edit = gtk::Button::builder()
                .child(
                    &adw::ButtonContent::builder()
                        .icon_name("wassup-edit-symbolic")
                        .label(gettext("Edit"))
                        .halign(gtk::Align::Start)
                        .build(),
                )
                .css_classes(["flat"])
                .build();
            edit.connect_clicked(glib::clone!(
                #[weak(rename_to = ui)]
                self,
                #[weak]
                popover,
                #[strong]
                msg,
                move |_| {
                    popover.popdown();
                    ui.start_edit(&msg);
                }
            ));
            content.append(&edit);
        }
        let delete = gtk::Button::builder()
            .child(
                &adw::ButtonContent::builder()
                    .icon_name("wassup-delete-symbolic")
                    .label(gettext("Delete"))
                    .halign(gtk::Align::Start)
                    .build(),
            )
            .css_classes(["flat"])
            .build();
        delete.connect_clicked(glib::clone!(
            #[weak(rename_to = ui)]
            self,
            #[weak]
            popover,
            #[strong]
            msg,
            move |_| {
                popover.popdown();
                ui.ask_delete(&msg);
            }
        ));
        content.append(&delete);
        popover.set_child(Some(&content));
        popover.set_parent(bubble);
        popover.set_pointing_to(Some(&gdk::Rectangle::new(at.0 as i32, at.1 as i32, 1, 1)));
        // A popover lives on its parent until removed.
        popover.connect_closed(|popover| {
            let popover = popover.clone();
            glib::idle_add_local_once(move || popover.unparent());
        });
        popover.popup();
    }

    /// Asks how to delete a message: for everyone, which only the author's own
    /// allow, or just for the user.
    fn ask_delete(self: &Rc<Self>, msg: &ipc::Message) {
        let dialog = adw::AlertDialog::builder()
            .heading(gettext("Delete this message?"))
            .close_response("cancel")
            .build();
        if msg.from_me && !msg.deleted {
            dialog.add_response("everyone", &gettext("Delete for Everyone"));
            dialog.set_response_appearance("everyone", adw::ResponseAppearance::Destructive);
        }
        dialog.add_response("me", &gettext("Delete for Me"));
        dialog.add_response("cancel", &gettext("Cancel"));
        dialog.connect_response(
            None,
            glib::clone!(
                #[weak(rename_to = ui)]
                self,
                #[strong]
                msg,
                move |_, response| {
                    if response != "everyone" && response != "me" {
                        return;
                    }
                    ui.delete_message(&msg, response == "everyone");
                }
            ),
        );
        dialog.present(Some(&self.window));
    }

    fn delete_message(&self, msg: &ipc::Message, for_everyone: bool) {
        let Some((account_id, chat_jid)) = self.open_ids() else {
            return;
        };
        // A reply or an edit of the message goes with it.
        let editing = self
            .reply
            .editing
            .borrow()
            .as_ref()
            .map(|(id, _)| id.clone());
        if self.reply.target.borrow().as_deref() == Some(msg.id.as_str())
            || editing.as_deref() == Some(msg.id.as_str())
        {
            self.cancel_reply();
        }
        self.send(request::Kind::DeleteMessage(ipc::DeleteMessage {
            account_id,
            chat_jid,
            message_id: msg.id.clone(),
            for_everyone,
        }));
    }

    fn react(&self, msg: &ipc::Message, emoji: &str) {
        let Some((account_id, chat_jid)) = self.open_ids() else {
            return;
        };
        self.send(request::Kind::React(ipc::React {
            account_id,
            chat_jid,
            message_id: msg.id.clone(),
            emoji: emoji.to_owned(),
        }));
    }

    /// Updates a message's reactions in the open chat.
    pub(super) fn reactions_changed(&self, changed: ipc::ReactionsChanged) {
        let open = self.is_current(&changed.account_id)
            && self.current_chat.borrow().as_deref() == Some(changed.chat_jid.as_str());
        if !open {
            return;
        }
        for pos in 0..self.messages.n_items() {
            let Some(item) = self
                .messages
                .item(pos)
                .and_downcast::<glib::BoxedAnyObject>()
            else {
                continue;
            };
            let mut msg = item.borrow_mut::<ipc::Message>();
            if msg.id == changed.message_id {
                msg.reactions = changed.reactions.clone();
                break;
            }
        }
        let label = self
            .rows
            .borrow()
            .get(&changed.message_id)
            .and_then(|r| r.reactions.upgrade());
        if let Some(label) = label {
            show_reactions(&label, &changed.reactions);
        }
    }
}

/// How long after sending a message can be edited, as whatsmeow has it; the
/// daemon enforces it, this only keeps the menu from offering a lost cause.
const EDIT_WINDOW_MS: i64 = 20 * 60 * 1000;

/// Whether a message can be edited: the user's own, text only, and recent.
/// A mention shows a name the composer would turn into bare digits, so
/// messages with one are left out.
fn can_edit(msg: &ipc::Message) -> bool {
    let age_ms = glib::real_time() / 1000 - msg.timestamp_ms;
    msg.from_me
        && !msg.deleted
        && msg.media.is_none()
        && msg.options.is_empty() // A shared contact or location.
        && msg.mentions.is_empty()
        && !msg.text.is_empty()
        && age_ms <= EDIT_WINDOW_MS
}

/// A message's reactions under its bubble: "❤️ 2 😂".
pub(super) fn show_reactions(label: &gtk::Label, reactions: &[ipc::Reaction]) {
    let text = reactions
        .iter()
        .map(|r| {
            if r.count > 1 {
                format!("{} {}", r.emoji, r.count)
            } else {
                r.emoji.clone()
            }
        })
        .collect::<Vec<_>>()
        .join("  ");
    label.set_label(&text);
    label.set_visible(!reactions.is_empty());
    // The space under the bubble that the reactions overlap.
    let spacer = label
        .parent()
        .and_downcast::<gtk::Overlay>()
        .and_then(|o| o.child())
        .and_then(|c| c.last_child());
    if let Some(spacer) = spacer {
        spacer.set_visible(!reactions.is_empty());
    }
    if reactions.iter().any(|r| r.mine) {
        label.add_css_class("mine");
    } else {
        label.remove_css_class("mine");
    }
}

/// Who sent a message, as a quote names them.
pub(super) fn sender_label(msg: &ipc::Message) -> String {
    if msg.from_me {
        gettext("You")
    } else if msg.sender_name.is_empty() {
        user_label(&msg.sender_jid)
    } else {
        msg.sender_name.clone()
    }
}

/// A message in a few words: its text, or what kind of media it is.
pub(super) fn summary(msg: &ipc::Message) -> String {
    match msg.media.as_ref() {
        _ if !msg.text.is_empty() => msg.text.clone(),
        Some(m) => kind_label(m.kind(), m.voice_note),
        None => String::new(),
    }
}

/// The name of a kind of attachment, as a message or quote without a caption
/// shows it.
pub(super) fn kind_label(kind: ipc::MediaKind, voice_note: bool) -> String {
    match kind {
        ipc::MediaKind::Image => gettext("Photo"),
        ipc::MediaKind::Video => gettext("Video"),
        ipc::MediaKind::Sticker => gettext("Sticker"),
        ipc::MediaKind::Document => gettext("Document"),
        ipc::MediaKind::Audio if voice_note => gettext("Voice message"),
        ipc::MediaKind::Audio => gettext("Audio"),
        ipc::MediaKind::Unspecified => String::new(),
    }
}

/// Shows the icon of a kind of attachment, or hides the image for none.
pub(super) fn show_kind_icon(image: &gtk::Image, kind: ipc::MediaKind) {
    let icon = match kind {
        ipc::MediaKind::Image | ipc::MediaKind::Video => Some("wassup-media-symbolic"),
        ipc::MediaKind::Sticker => Some("wassup-stickers-symbolic"),
        ipc::MediaKind::Document => Some("wassup-document-symbolic"),
        ipc::MediaKind::Audio => Some("wassup-voice-note-symbolic"),
        ipc::MediaKind::Unspecified => None,
    };
    image.set_icon_name(icon);
    image.set_visible(icon.is_some());
}
