//! What a business offers under its message: answers, links and codes.

use super::*;
use gettextrs::gettext;

/// Fills the box at the end of a bubble with a button for each option.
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
        content.append(&label(&option.label, "option-label"));
        let detail = detail(option);
        if !detail.is_empty() {
            let detail = label(&detail, "caption");
            detail.add_css_class("dim-label");
            content.append(&detail);
        }
        let button = gtk::Button::builder()
            .child(&content)
            .css_classes(["flat", "bubble-action"])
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

/// Whether an option is shown. Nobody answers a message of their own, such as
/// one sent from a business's phone, but its links still work.
fn offered(msg: &ipc::Message, option: &ipc::Option) -> bool {
    let answers = [&option.url, &option.phone, &option.code]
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
    fn choose_option(&self, msg: &ipc::Message, position: u32, option: &ipc::Option) {
        if !option.url.is_empty() {
            self.open_link(&option.url);
        } else if !option.phone.is_empty() {
            self.open_link(&format!("tel:{}", option.phone));
        } else if !option.code.is_empty() {
            self.window.clipboard().set_text(&option.code);
            self.toast(&gettext("Copied"));
        } else {
            self.send(request::Kind::ChooseOption(ipc::ChooseOption {
                account_id: msg.account_id.clone(),
                chat_jid: msg.chat_jid.clone(),
                message_id: msg.id.clone(),
                option: position,
            }));
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn own_messages_offer_no_answers() {
        let answer = ipc::Option::default();
        let link = ipc::Option {
            url: "https://example.org".into(),
            ..Default::default()
        };
        let mut msg = ipc::Message::default();
        assert!(offered(&msg, &answer) && offered(&msg, &link));
        msg.from_me = true;
        assert!(!offered(&msg, &answer) && offered(&msg, &link));
        msg.deleted = true;
        assert!(!offered(&msg, &link));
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
