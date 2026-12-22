//! Forwarding a message to other chats.

use super::*;
use gettextrs::gettext;

/// A chat the picker offers: its lowercase title to search by, its id, and
/// its check mark.
type Choice = (String, String, gtk::CheckButton);

impl Window {
    /// Opens the chat picker; the message goes to the chats checked in it.
    pub(super) fn ask_forward(self: &Rc<Self>, msg: &ipc::Message) {
        let Some(account_id) = self.account.borrow().as_ref().map(|a| a.id.clone()) else {
            return;
        };
        let list = gtk::ListBox::builder()
            .selection_mode(gtk::SelectionMode::None)
            .css_classes(["navigation-sidebar"])
            .build();
        let mut choices: Vec<Choice> = Vec::new();
        // Locked chats and channels, where followers cannot post, are left out.
        for chat in (0..self.chats.n_items())
            .filter_map(|i| self.chat_at(i))
            .map(|c| c.borrow::<ipc::Chat>().clone())
            .filter(|c| !c.locked && !c.is_channel)
        {
            let avatar = adw::Avatar::builder().size(32).show_initials(true).build();
            avatar_placeholder(&avatar, &chat);
            if !chat.avatar_path.is_empty() {
                show_avatar(&avatar, &chat.avatar_path, || true);
            }
            let title = chat_title(&chat);
            let check = gtk::CheckButton::builder().can_focus(false).build();
            let row = gtk::Box::builder()
                .spacing(12)
                .margin_top(4)
                .margin_bottom(4)
                .build();
            row.append(&check);
            row.append(&avatar);
            row.append(
                &gtk::Label::builder()
                    .label(&title)
                    .xalign(0.0)
                    .hexpand(true)
                    .ellipsize(gtk::pango::EllipsizeMode::End)
                    .build(),
            );
            list.append(&row);
            choices.push((title.to_lowercase(), chat.jid.clone(), check));
        }
        let choices = Rc::new(choices);

        let search = gtk::SearchEntry::builder()
            .placeholder_text(gettext("Search chats"))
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
                .is_some_and(|(title, ..)| title.contains(query.borrow().as_str()))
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
            .label(gettext("Forward"))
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
            .title(gettext("Forward to"))
            .content_width(380)
            .content_height(520)
            .child(&view)
            .build();
        send.connect_clicked(glib::clone!(
            #[weak(rename_to = ui)]
            self,
            #[weak]
            dialog,
            #[strong]
            msg,
            #[strong]
            choices,
            move |_| {
                dialog.close();
                let chat_jids = choices
                    .iter()
                    .filter(|(.., check)| check.is_active())
                    .map(|(_, jid, _)| jid.clone())
                    .collect();
                if let Some(chat) = ui.current_chat.borrow().clone()
                    && let Some(id) = ui.send(request::Kind::ForwardMessage(ipc::ForwardMessage {
                        account_id: account_id.clone(),
                        source_chat_jid: chat,
                        message_id: msg.id.clone(),
                        chat_jids,
                    }))
                {
                    ui.forward_request.set(id);
                }
            }
        ));
        dialog.present(Some(&self.window));
        search.grab_focus();
    }
}
