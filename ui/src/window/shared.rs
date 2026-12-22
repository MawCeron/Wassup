//! The people and places shared in a message, and where its poll goes.

use super::*;
use gettextrs::gettext;

/// Size of a place's map, the one the daemon draws.
const MAP_WIDTH: i32 = 300;
const MAP_HEIGHT: i32 = 150;
const PIN_WIDTH: i32 = 24;
const PIN_HEIGHT: i32 = 32;

/// Whether a message shows people, a place or a poll instead of its text.
pub(super) fn is_shared(msg: &ipc::Message) -> bool {
    !msg.deleted && (!msg.contacts.is_empty() || msg.place.is_some() || msg.poll.is_some())
}

/// Fills `shared`, above the time, with the people, place or poll of a message,
/// and `actions`, at the end of the bubble, with what can be done with one
/// person. Several people have their actions next to each. A map with nothing
/// written under it carries the time itself, in the widgets returned.
pub(super) fn show_shared(
    shared: &gtk::Box,
    actions: &gtk::Box,
    msg: &ipc::Message,
    owner: &Owner,
) -> Option<(gtk::Label, gtk::Image)> {
    while let Some(old) = shared.first_child() {
        shared.remove(&old);
    }
    shared.set_visible(is_shared(msg));
    shared.remove_css_class("map-only");
    if !is_shared(msg) {
        return None;
    }
    if let Some(poll) = &msg.poll {
        show_poll(shared, actions, msg, poll, owner);
        return None;
    }
    if let Some(place) = &msg.place {
        let ui = owner.get().and_then(std::rc::Weak::upgrade);
        let point = place.latitude.zip(place.longitude);
        let maps = ui.is_some_and(|ui| {
            if let Some(point) = point.filter(|_| ui.maps.get() && place.map_path.is_empty()) {
                ui.request_map(&msg.account_id, point);
            }
            ui.maps.get()
        });
        let (card, footer) = place_card(place, maps, owner);
        shared.append(&card);
        if footer.is_some() {
            shared.add_css_class("map-only");
        }
        return footer;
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
    None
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

/// A place on its map, up to the edges of the bubble. Until the map arrives
/// it shows the picture the sender attached, if any. With maps turned off and
/// no picture, it is a row with an icon. Pressing it opens the map.
fn place_card(
    place: &ipc::Place,
    maps: bool,
    owner: &Owner,
) -> (gtk::Button, Option<(gtk::Label, gtk::Image)>) {
    let point = place.latitude.zip(place.longitude);
    let drawn = maps && !place.map_path.is_empty();
    let on_map = (maps && point.is_some()) || !place.picture_path.is_empty();
    let labels = place_labels(place, on_map);
    let mut footer = None;
    let content: gtk::Widget = if on_map {
        let content = gtk::Box::new(gtk::Orientation::Vertical, 6);
        let map = map_picture(if drawn {
            &place.map_path
        } else {
            &place.picture_path
        });
        if drawn {
            map.add_overlay(
                &gtk::Label::builder()
                    .label("© OpenStreetMap")
                    .halign(gtk::Align::Start)
                    .valign(gtk::Align::End)
                    .css_classes(["caption", "map-note"])
                    .build(),
            );
        }
        if labels.first_child().is_none() {
            let time = gtk::Label::builder().css_classes(["caption"]).build();
            let status = gtk::Image::new();
            let row = gtk::Box::builder()
                .spacing(4)
                .halign(gtk::Align::End)
                .valign(gtk::Align::End)
                .css_classes(["map-note"])
                .build();
            row.append(&time);
            row.append(&status);
            map.add_overlay(&row);
            footer = Some((time, status));
        }
        content.append(&map);
        labels.add_css_class("under-map");
        labels.set_visible(footer.is_none());
        content.append(&labels);
        content.upcast()
    } else {
        let row = gtk::Box::builder().spacing(8).build();
        row.append(&gtk::Image::from_icon_name("wassup-location-symbolic"));
        row.append(&labels);
        row.upcast()
    };
    let button = gtk::Button::builder()
        .child(&content)
        .css_classes(["flat", if on_map { "place-map" } else { "place" }])
        .build();
    button.update_property(&[gtk::accessible::Property::Label(&gettext("Location"))]);
    if let Some((latitude, longitude)) = point {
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
    (button, footer)
}

/// What is written about a place. On a map, nothing says it is a location.
fn place_labels(place: &ipc::Place, on_map: bool) -> gtk::Box {
    let labels = gtk::Box::new(gtk::Orientation::Vertical, 2);
    let add = |text: &str, classes: &[&str]| {
        let label = line(text, classes);
        label.set_max_width_chars(32); // Wraps instead of widening the map.
        labels.append(&label);
    };
    if !place.name.is_empty() {
        add(&place.name, &["heading"]);
    } else if !on_map {
        add(&gettext("Location"), &["heading"]);
    }
    if !place.address.is_empty() {
        add(&place.address, &["caption"]);
    } else if place.name.is_empty()
        && !on_map
        && let Some((latitude, longitude)) = place.latitude.zip(place.longitude)
    {
        let point = format!("{latitude:.6}, {longitude:.6}");
        add(&point, &["caption", "dim-label"]);
    }
    if !place.comment.is_empty() {
        add(&place.comment, &[]);
    }
    if place.live {
        let note = gettext("Live location: follow it on your phone");
        add(&note, &["caption", "dim-label"]);
    }
    labels
}

/// A map with a pin on its center. Without a file, only the pin.
fn map_picture(path: &str) -> gtk::Overlay {
    let picture = gtk::Picture::builder()
        .content_fit(gtk::ContentFit::Cover)
        .width_request(MAP_WIDTH)
        .height_request(MAP_HEIGHT)
        .css_classes(["map"])
        .build();
    if !path.is_empty() {
        let weak = picture.downgrade();
        let scale = picture.scale_factor().max(1);
        load_texture(path, MAP_WIDTH, MAP_HEIGHT, scale, move |t| {
            if let Some(picture) = weak.upgrade() {
                picture.set_paintable(Some(&t));
            }
        });
    }
    let map = gtk::Overlay::builder().child(&picture).build();
    // Its tip is on the point, so the pin goes half its height up.
    let pin =
        gtk::Picture::for_resource("/io/github/MawCeron/Wassup/backgrounds/wassup-map-pin.svg");
    pin.set_size_request(PIN_WIDTH, PIN_HEIGHT);
    pin.set_can_shrink(true);
    pin.set_halign(gtk::Align::Center);
    pin.set_valign(gtk::Align::Center);
    pin.set_margin_bottom(PIN_HEIGHT);
    map.add_overlay(&pin);
    map
}

pub(super) fn line(text: &str, classes: &[&str]) -> gtk::Label {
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

    /// Shows a person's picture in the messages on screen that share them or
    /// have their vote, and in the list of votes.
    pub(super) fn show_person_avatar(&self, jid: &str, path: &str) {
        self.change_messages(|msg| {
            let mut changed = false;
            for contact in &mut msg.contacts {
                if contact.chat_jid == jid && contact.avatar_path != path {
                    contact.avatar_path = path.to_owned();
                    changed = true;
                }
            }
            let options = msg.poll.iter_mut().flat_map(|p| &mut p.options);
            for voter in options.flat_map(|o| &mut o.voters) {
                if voter.jid == jid && voter.avatar_path != path {
                    voter.avatar_path = path.to_owned();
                    changed = true;
                }
            }
            changed
        });
        for (_, face) in self.vote_faces.borrow().iter().filter(|(j, _)| j == jid) {
            if let Some(face) = face.upgrade() {
                show_avatar(&face, path, || true);
            }
        }
    }

    /// Asks the daemon for the map around a point, once per connection.
    fn request_map(&self, account_id: &str, (latitude, longitude): (f64, f64)) {
        let key = format!("{latitude},{longitude}");
        if self.maps_requested.borrow_mut().insert(key) {
            self.send(request::Kind::FetchMap(ipc::FetchMap {
                account_id: account_id.to_owned(),
                latitude,
                longitude,
            }));
        }
    }

    /// Shows a map that arrived in the messages on screen with its place.
    pub(super) fn show_map(&self, map: &ipc::MapReady) {
        self.change_messages(|msg| match &mut msg.place {
            Some(place)
                if place.latitude == Some(map.latitude)
                    && place.longitude == Some(map.longitude)
                    && place.map_path != map.path =>
            {
                place.map_path = map.path.clone();
                true
            }
            _ => false,
        });
    }

    /// Turns maps on or off, also in the messages on screen.
    pub(super) fn set_maps(&self, on: bool) {
        if self.maps.replace(on) != on {
            self.change_messages(|msg| msg.place.is_some());
        }
    }

    /// Builds again the rows of the messages that `change` says it changed.
    pub(super) fn change_messages(&self, mut change: impl FnMut(&mut ipc::Message) -> bool) {
        for pos in 0..self.messages.n_items() {
            let Some(item) = self
                .messages
                .item(pos)
                .and_downcast::<glib::BoxedAnyObject>()
            else {
                continue;
            };
            let mut msg = item.borrow::<ipc::Message>().clone();
            if change(&mut msg) {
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
