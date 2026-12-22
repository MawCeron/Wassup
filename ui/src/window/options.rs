//! What can be done with a message: the answers, links and codes a business
//! offers, and the people and places someone shares.

use super::*;
use gettextrs::gettext;

/// Fills the box under a message's text with a button for each option.
pub(super) fn show_options(options: &gtk::Box, msg: &ipc::Message, owner: &Owner) {
    while let Some(old) = options.first_child() {
        options.remove(&old);
    }
    for (position, option) in msg.options.iter().enumerate() {
        if !offered(msg, option) {
            continue;
        }
        let label = |text: &str, class: &str| {
            gtk::Label::builder()
                .label(text)
                .wrap(true)
                .wrap_mode(gtk::pango::WrapMode::WordChar)
                .justify(gtk::Justification::Center)
                .css_classes([class])
                .build()
        };
        let content = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .valign(gtk::Align::Center)
            .build();
        if !option.picture_path.is_empty() {
            let picture = gtk::Picture::builder()
                .content_fit(gtk::ContentFit::Cover)
                .width_request(MAP_WIDTH)
                .height_request(MAP_HEIGHT)
                .overflow(gtk::Overflow::Hidden)
                .margin_bottom(4)
                .css_classes(["link-thumb"])
                .build();
            let weak = picture.downgrade();
            load_texture(
                &option.picture_path,
                MAP_WIDTH,
                MAP_HEIGHT,
                picture.scale_factor().max(1),
                move |t| {
                    if let Some(picture) = weak.upgrade() {
                        picture.set_paintable(Some(&t));
                    }
                },
            );
            content.append(&picture);
        }
        content.append(&label(&option.label, "option-label"));
        let detail = detail(option);
        if !detail.is_empty() {
            let detail = label(&detail, "caption");
            detail.add_css_class("dim-label");
            content.append(&detail);
        }
        let button = gtk::Button::builder()
            .child(&content)
            .css_classes(["flat", "link-card"])
            .build();
        button.connect_clicked({
            let (owner, msg, option) = (owner.clone(), msg.clone(), option.clone());
            move |_| {
                if let Some(ui) = owner.get().and_then(std::rc::Weak::upgrade) {
                    ui.choose_option(&msg, position as u32, &option);
                }
            }
        });
        options.append(&button);
    }
    options.set_visible(options.first_child().is_some());
}

/// Size of the piece of a map a location comes with.
const MAP_WIDTH: i32 = 240;
const MAP_HEIGHT: i32 = 120;

/// Whether an option is shown. Nobody answers a message of their own, such as
/// one sent from a business's phone, but its links and contacts still work.
fn offered(msg: &ipc::Message, option: &ipc::Option) -> bool {
    let answers = [&option.url, &option.phone, &option.code, &option.chat_jid]
        .iter()
        .all(|s| s.is_empty());
    !msg.deleted && !(msg.from_me && answers)
}

/// The second line of an option: where a link goes, the number it calls or
/// the code it copies, so that nothing happens by surprise.
fn detail(option: &ipc::Option) -> String {
    if !option.url.is_empty() {
        link_host(&option.url)
    } else if !option.phone.is_empty() {
        option.phone.clone()
    } else if !option.code.is_empty() {
        option.code.clone()
    } else {
        option.description.clone()
    }
}

impl Window {
    fn choose_option(self: &Rc<Self>, msg: &ipc::Message, position: u32, option: &ipc::Option) {
        if !option.url.is_empty() {
            self.open_link(&option.url);
        } else if !option.phone.is_empty() {
            self.open_link(&format!("tel:{}", option.phone));
        } else if !option.code.is_empty() {
            self.window.clipboard().set_text(&option.code);
            self.toast(&gettext("Copied"));
        } else if !option.chat_jid.is_empty() {
            self.open_person(&option.chat_jid, &msg.text);
        } else {
            self.send(request::Kind::ChooseOption(ipc::ChooseOption {
                account_id: msg.account_id.clone(),
                chat_jid: msg.chat_jid.clone(),
                message_id: msg.id.clone(),
                option: position,
            }));
        }
    }

    /// Opens the chat with a person, which may not exist yet: it then joins
    /// the list with its first message. `shared` is the text of the message
    /// they were shared in, their name when it was only them.
    fn open_person(self: &Rc<Self>, jid: &str, shared: &str) {
        let Some(account_id) = self.account.borrow().as_ref().map(|a| a.id.clone()) else {
            return;
        };
        if self.position_of(jid).is_some() {
            return self.show_chat(&account_id, jid);
        }
        self.chat_selection.set_selected(gtk::INVALID_LIST_POSITION);
        self.open_chat(&ipc::Chat {
            account_id,
            jid: jid.to_owned(),
            name: if shared.contains('\n') {
                String::new() // Several people: the number says which one.
            } else {
                shared.to_owned()
            },
            ..Default::default()
        });
    }

    /// Follows the first message of a new chat to where it was stored: the
    /// server may know the person by another id than their number.
    pub(super) fn follow_new_chat(&self, msg: &ipc::Message) {
        let Some(open) = self.current_chat.borrow().clone() else {
            return;
        };
        if msg.from_me && open != msg.chat_jid && self.position_of(&open).is_none() {
            self.open_chat(&ipc::Chat {
                account_id: msg.account_id.clone(),
                jid: msg.chat_jid.clone(),
                name: self.header_title.label().into(),
                ..Default::default()
            });
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn own_messages_offer_no_answers() {
        let answer = ipc::Option::default();
        let person = ipc::Option {
            chat_jid: "15550100000@s.whatsapp.net".into(),
            ..Default::default()
        };
        let mut msg = ipc::Message::default();
        assert!(offered(&msg, &answer) && offered(&msg, &person));
        msg.from_me = true;
        assert!(!offered(&msg, &answer) && offered(&msg, &person));
        msg.deleted = true;
        assert!(!offered(&msg, &person));
    }

    #[test]
    fn an_option_says_what_it_does() {
        let option = |url: &str, phone: &str, code: &str, description: &str| ipc::Option {
            label: "Label".into(),
            url: url.into(),
            phone: phone.into(),
            code: code.into(),
            description: description.into(),
            ..Default::default()
        };
        assert_eq!(
            detail(&option("https://example.org/a?b", "", "", "x")),
            "example.org"
        );
        assert_eq!(detail(&option("", "+15550100000", "", "")), "+15550100000");
        assert_eq!(detail(&option("", "", "123456", "")), "123456");
        assert_eq!(detail(&option("", "", "", "New orders")), "New orders");
        assert_eq!(detail(&option("", "", "", "")), "");
    }
}
