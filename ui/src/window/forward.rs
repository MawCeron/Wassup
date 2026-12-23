//! Picking chats or people from a list: who to forward a message to, and who
//! to share in the open chat.

use super::*;
use gettextrs::gettext;

/// What the picker offers: a title, a second line that can be empty, the id
/// it stands for, and its picture.
struct Item {
    title: String,
    detail: String,
    id: String,
    avatar: adw::Avatar,
}

/// The texts of a picker.
struct Texts {
    title: String,
    search: String,
    accept: String,
}

/// An item in the list: its lowercase text to search by, its id, and its
/// check mark.
type Choice = (String, String, gtk::CheckButton);

impl Window {
    /// Opens the chat picker; the message goes to the chats checked in it.
    pub(super) fn ask_forward(self: &Rc<Self>, msg: &ipc::Message) {
        let Some(account_id) = self.account.borrow().as_ref().map(|a| a.id.clone()) else {
            return;
        };
        // Locked chats and channels, where followers cannot post, are left out.
        let items = (0..self.chats.n_items())
            .filter_map(|i| self.chat_at(i))
            .map(|c| c.borrow::<ipc::Chat>().clone())
            .filter(|c| !c.locked && !c.is_channel)
            .map(|chat| {
                let avatar = adw::Avatar::builder().size(32).show_initials(true).build();
                avatar_placeholder(&avatar, &chat);
                if !chat.avatar_path.is_empty() {
                    show_avatar(&avatar, &chat.avatar_path, || true);
                }
                Item {
                    title: chat_title(&chat),
                    detail: String::new(),
                    id: chat.jid,
                    avatar,
                }
            })
            .collect();
        let texts = Texts {
            title: gettext("Forward to"),
            search: gettext("Search chats"),
            accept: gettext("Forward"),
        };
        let (ui, message_id) = (Rc::downgrade(self), msg.id.clone());
        self.pick(texts, items, move |chat_jids| {
            let Some(ui) = ui.upgrade() else { return };
            if let Some(chat) = ui.current_chat.borrow().clone()
                && let Some(id) = ui.send(request::Kind::ForwardMessage(ipc::ForwardMessage {
                    account_id: account_id.clone(),
                    source_chat_jid: chat,
                    message_id: message_id.clone(),
                    chat_jids,
                }))
            {
                ui.forward_request.set(id);
            }
        });
    }

    /// Asks for the address book, to pick who to share in the open chat.
    pub(super) fn ask_contacts(&self) {
        let Some((account_id, chat_jid)) = self.open_ids() else {
            return;
        };
        if let Some(id) = self.send(request::Kind::ListContacts(ipc::ListContacts {
            account_id,
        })) {
            self.contacts_request.replace(Some((id, chat_jid)));
        }
    }

    /// Opens the people picker; those checked are shared in the chat that was
    /// open when it was asked for.
    pub(super) fn show_contacts(self: &Rc<Self>, request_id: u64, people: Vec<ipc::Participant>) {
        let Some((account_id, open)) = self.open_ids() else {
            return;
        };
        let asked = self
            .contacts_request
            .borrow_mut()
            .take_if(|(id, _)| *id == request_id)
            .map(|(_, chat)| chat);
        if asked.as_ref() != Some(&open) {
            return; // Another chat is open by now.
        }
        if people.is_empty() {
            return self.toast(&gettext("There are no contacts to send"));
        }
        // ponytail: a row per contact; a list view if big address books are slow.
        let items = people
            .into_iter()
            .map(|p| {
                let avatar = adw::Avatar::new(32, Some(&p.name), true);
                if !p.avatar_path.is_empty() {
                    show_avatar(&avatar, &p.avatar_path, || true);
                }
                Item {
                    detail: user_label(&p.jid),
                    title: p.name,
                    id: p.jid,
                    avatar,
                }
            })
            .collect();
        let texts = Texts {
            title: gettext("Send Contacts"),
            search: gettext("Search contacts"),
            accept: gettext("Send"),
        };
        let ui = Rc::downgrade(self);
        self.pick(texts, items, move |contact_jids| {
            if let Some(ui) = ui.upgrade() {
                ui.send(request::Kind::SendContacts(ipc::SendContacts {
                    account_id: account_id.clone(),
                    chat_jid: open.clone(),
                    contact_jids,
                }));
            }
        });
    }

    /// Opens a list to check items in, and tells the ids of those checked.
    fn pick(&self, texts: Texts, items: Vec<Item>, picked: impl Fn(Vec<String>) + 'static) {
        let list = gtk::ListBox::builder()
            .selection_mode(gtk::SelectionMode::None)
            .css_classes(["navigation-sidebar"])
            .build();
        let mut choices: Vec<Choice> = Vec::new();
        for item in items {
            let check = gtk::CheckButton::builder().can_focus(false).build();
            let row = gtk::Box::builder()
                .spacing(12)
                .margin_top(4)
                .margin_bottom(4)
                .build();
            row.append(&check);
            row.append(&item.avatar);
            let labels = gtk::Box::builder()
                .orientation(gtk::Orientation::Vertical)
                .valign(gtk::Align::Center)
                .hexpand(true)
                .build();
            for (text, classes) in [
                (&item.title, &[][..]),
                (&item.detail, &["caption", "dim-label"][..]),
            ] {
                if !text.is_empty() {
                    labels.append(
                        &gtk::Label::builder()
                            .label(text)
                            .xalign(0.0)
                            .ellipsize(gtk::pango::EllipsizeMode::End)
                            .css_classes(classes.to_vec())
                            .build(),
                    );
                }
            }
            row.append(&labels);
            list.append(&row);
            let text = format!("{} {}", item.title, item.detail).to_lowercase();
            choices.push((text, item.id, check));
        }
        let choices = Rc::new(choices);

        let search = gtk::SearchEntry::builder()
            .placeholder_text(texts.search)
            .margin_start(12)
            .margin_end(12)
            .margin_bottom(6)
            .build();
        own_search_icon(&search);
        let query = Rc::new(RefCell::new(String::new()));
        list.set_filter_func(glib::clone!(
            #[strong]
            choices,
            #[strong]
            query,
            move |row| choices
                .get(row.index() as usize)
                .is_some_and(|(text, ..)| text.contains(query.borrow().as_str()))
        ));
        search.connect_search_changed(glib::clone!(
            #[weak]
            list,
            #[strong]
            query,
            move |entry| {
                *query.borrow_mut() = entry.text().to_lowercase();
                list.invalidate_filter();
            }
        ));

        let send = gtk::Button::builder()
            .label(texts.accept)
            .sensitive(false)
            .css_classes(["suggested-action"])
            .build();
        // The row's check mark follows a click anywhere on the row.
        list.connect_row_activated(glib::clone!(
            #[strong]
            choices,
            move |_, row| {
                if let Some((.., check)) = choices.get(row.index() as usize) {
                    check.set_active(!check.is_active());
                }
            }
        ));
        for (.., check) in choices.iter() {
            check.connect_toggled(glib::clone!(
                #[strong]
                choices,
                #[weak]
                send,
                move |_| send.set_sensitive(choices.iter().any(|(.., c)| c.is_active()))
            ));
        }

        let scroll = gtk::ScrolledWindow::builder()
            .child(&list)
            .vexpand(true)
            .hscrollbar_policy(gtk::PolicyType::Never)
            .build();
        let body = gtk::Box::new(gtk::Orientation::Vertical, 0);
        body.append(&search);
        body.append(&scroll);
        let header = adw::HeaderBar::new();
        header.pack_end(&send);
        let view = adw::ToolbarView::new();
        view.add_top_bar(&header);
        view.set_content(Some(&body));
        let dialog = adw::Dialog::builder()
            .title(texts.title)
            .content_width(380)
            .content_height(520)
            .child(&view)
            .build();
        send.connect_clicked(glib::clone!(
            #[weak]
            dialog,
            #[strong]
            choices,
            move |_| {
                dialog.close();
                picked(
                    choices
                        .iter()
                        .filter(|(.., check)| check.is_active())
                        .map(|(_, id, _)| id.clone())
                        .collect(),
                );
            }
        ));
        dialog.present(Some(&self.window));
        search.grab_focus();
    }
}
