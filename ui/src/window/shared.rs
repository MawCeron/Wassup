//! The people and places shared in a message.

use super::*;
use gettextrs::gettext;

/// Size of the piece of a map a location comes with.
const MAP_WIDTH: i32 = 280;
const MAP_HEIGHT: i32 = 150;

/// Whether a message shows people or a place instead of its text.
pub(super) fn is_shared(msg: &ipc::Message) -> bool {
    !msg.deleted && (!msg.contacts.is_empty() || msg.place.is_some())
}

/// Fills `shared`, above the time, with the people or the place of a message,
/// and `actions`, at the end of the bubble, with what can be done with one
/// person. Several people have their actions next to each.
pub(super) fn show_shared(
    shared: &gtk::Box,
    actions: &gtk::Box,
    msg: &ipc::Message,
    owner: &Owner,
) {
    while let Some(old) = shared.first_child() {
        shared.remove(&old);
    }
    shared.set_visible(is_shared(msg));
    if !is_shared(msg) {
        return;
    }
    if let Some(place) = &msg.place {
        shared.append(&place_card(place, owner));
    }
    for contact in &msg.contacts {
        shared.append(&contact_card(contact));
        if let Some(ui) = owner.get().and_then(std::rc::Weak::upgrade)
            && !contact.chat_jid.is_empty()
        {
            ui.request_avatar(&msg.account_id, &contact.chat_jid);
        }
        let Some(buttons) = contact_actions(contact, owner) else {
            continue;
        };
        if msg.contacts.len() == 1 {
            actions.append(&buttons);
            actions.set_visible(true);
        } else {
            shared.append(&buttons);
        }
    }
}

fn contact_card(contact: &ipc::SharedContact) -> gtk::Box {
    let avatar = adw::Avatar::new(40, Some(&contact.name), !contact.name.is_empty());
    if !contact.avatar_path.is_empty() {
        show_avatar(&avatar, &contact.avatar_path, || true);
    }
    let labels = gtk::Box::builder()
        .orientation(gtk::Orientation::Vertical)
        .valign(gtk::Align::Center)
        .build();
    let name = if contact.name.is_empty() {
        gettext("Contact")
    } else {
        contact.name.clone()
    };
    labels.append(&line(&name, &["heading"]));
    if !contact.phone.is_empty() {
        labels.append(&line(&contact.phone, &["caption", "dim-label"]));
    }
    let card = gtk::Box::builder()
        .spacing(12)
        .width_request(240)
        .margin_top(4)
        .margin_bottom(4)
        .build();
    card.append(&avatar);
    card.append(&labels);
    card
}

/// Writing to a person and copying their number, side by side.
fn contact_actions(contact: &ipc::SharedContact, owner: &Owner) -> Option<gtk::Box> {
    let row = gtk::Box::builder().homogeneous(true).build();
    let add = |label: String, run: fn(&Rc<Window>, &ipc::SharedContact)| {
        let button = gtk::Button::builder()
            .child(
                &gtk::Label::builder()
                    .label(label)
                    .css_classes(["option-label"])
                    .build(),
            )
            .css_classes(["flat", "bubble-action"])
            .build();
        let (owner, contact) = (owner.clone(), contact.clone());
        button.connect_clicked(move |_| {
            if let Some(ui) = owner.get().and_then(std::rc::Weak::upgrade) {
                run(&ui, &contact);
            }
        });
        row.append(&button);
    };
    if !contact.chat_jid.is_empty() {
        add(gettext("Message"), |ui, contact| ui.open_person(contact));
    }
    if !contact.phone.is_empty() {
        add(gettext("Copy Number"), |ui, contact| {
            ui.window.clipboard().set_text(&contact.phone);
            ui.toast(&gettext("Copied"));
        });
    }
    row.first_child().is_some().then_some(row)
}

/// A place, with its piece of a map when the sender attached one. Pressing it
/// opens the map.
fn place_card(place: &ipc::Place, owner: &Owner) -> gtk::Button {
    let content = gtk::Box::new(gtk::Orientation::Vertical, 6);
    let row = gtk::Box::builder().spacing(8).build();
    if place.picture_path.is_empty() {
        row.append(&gtk::Image::from_icon_name("wassup-location-symbolic"));
    } else {
        let picture = gtk::Picture::builder()
            .content_fit(gtk::ContentFit::Cover)
            .width_request(MAP_WIDTH)
            .height_request(MAP_HEIGHT)
            .overflow(gtk::Overflow::Hidden)
            .css_classes(["media"])
            .build();
        let weak = picture.downgrade();
        load_texture(
            &place.picture_path,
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
    let name = if place.name.is_empty() {
        gettext("Location")
    } else {
        place.name.clone()
    };
    let labels = gtk::Box::new(gtk::Orientation::Vertical, 2);
    labels.append(&line(&name, &["heading"]));
    if !place.address.is_empty() {
        labels.append(&line(&place.address, &["caption"]));
    } else if place.name.is_empty()
        && let Some((latitude, longitude)) = place.latitude.zip(place.longitude)
    {
        let point = format!("{latitude:.6}, {longitude:.6}");
        labels.append(&line(&point, &["caption", "dim-label"]));
    }
    if !place.comment.is_empty() {
        labels.append(&line(&place.comment, &[]));
    }
    if place.live {
        let note = gettext("Live location: follow it on your phone");
        labels.append(&line(&note, &["caption", "dim-label"]));
    }
    row.append(&labels);
    content.append(&row);
    let button = gtk::Button::builder()
        .child(&content)
        .css_classes(["flat", "place"])
        .build();
    if let Some((latitude, longitude)) = place.latitude.zip(place.longitude) {
        button.set_tooltip_text(Some(&gettext("Open Map")));
        let owner = owner.clone();
        button.connect_clicked(move |_| {
            if let Some(ui) = owner.get().and_then(std::rc::Weak::upgrade) {
                ui.open_link(&map_url(latitude, longitude, ui.google_maps.get()));
            }
        });
    } else {
        button.set_can_target(false);
        button.set_focusable(false);
    }
    button
}

fn line(text: &str, classes: &[&str]) -> gtk::Label {
    gtk::Label::builder()
        .label(text)
        .xalign(0.0)
        .wrap(true)
        .wrap_mode(gtk::pango::WrapMode::WordChar)
        .css_classes(classes.to_vec())
        .build()
}

/// The page that shows a point, made from its coordinates: the address that
/// comes in a message can be any.
fn map_url(latitude: f64, longitude: f64, google: bool) -> String {
    if google {
        format!("https://www.google.com/maps/search/?api=1&query={latitude:.6}%2C{longitude:.6}")
    } else {
        format!(
            "https://www.openstreetmap.org/?mlat={latitude:.6}&mlon={longitude:.6}#map=17/{latitude:.6}/{longitude:.6}"
        )
    }
}

impl Window {
    /// Opens the chat with a person, which may not exist yet: it then joins
    /// the list with its first message.
    fn open_person(self: &Rc<Self>, contact: &ipc::SharedContact) {
        let Some(account_id) = self.account.borrow().as_ref().map(|a| a.id.clone()) else {
            return;
        };
        if self.position_of(&contact.chat_jid).is_some() {
            return self.show_chat(&account_id, &contact.chat_jid);
        }
        self.chat_selection.set_selected(gtk::INVALID_LIST_POSITION);
        self.open_chat(&ipc::Chat {
            account_id,
            jid: contact.chat_jid.clone(),
            name: contact.name.clone(),
            avatar_path: contact.avatar_path.clone(),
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

    /// Shows a person's picture in the messages on screen that share them.
    pub(super) fn show_person_avatar(&self, jid: &str, path: &str) {
        for pos in 0..self.messages.n_items() {
            let Some(item) = self
                .messages
                .item(pos)
                .and_downcast::<glib::BoxedAnyObject>()
            else {
                continue;
            };
            let mut msg = item.borrow::<ipc::Message>().clone();
            let mut changed = false;
            for contact in &mut msg.contacts {
                if contact.chat_jid == jid && contact.avatar_path != path {
                    contact.avatar_path = path.to_owned();
                    changed = true;
                }
            }
            if changed {
                self.messages
                    .splice(pos, 1, &[glib::BoxedAnyObject::new(msg)]);
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn places_open_in_the_chosen_map() {
        assert_eq!(
            map_url(19.4326, -99.1332, false),
            "https://www.openstreetmap.org/?mlat=19.432600&mlon=-99.133200#map=17/19.432600/-99.133200"
        );
        assert_eq!(
            map_url(19.4326, -99.1332, true),
            "https://www.google.com/maps/search/?api=1&query=19.432600%2C-99.133200"
        );
    }

    #[test]
    fn a_deleted_message_shows_nothing_shared() {
        let mut msg = ipc::Message {
            place: Some(ipc::Place::default()),
            ..Default::default()
        };
        assert!(is_shared(&msg));
        msg.deleted = true;
        assert!(!is_shared(&msg) && !is_shared(&ipc::Message::default()));
    }
}
