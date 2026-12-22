//! Sending a location, from a map link or from coordinates.

use super::*;
use gettextrs::gettext;

impl Window {
    /// Asks for a place and shares it in the open chat.
    pub(super) fn ask_location(self: &Rc<Self>) {
        let Some((account_id, chat_jid)) = self.open_ids() else {
            return;
        };
        let place = adw::EntryRow::builder()
            .title(gettext("Map link or coordinates"))
            .build();
        let name = adw::EntryRow::builder()
            .title(gettext("Name (optional)"))
            .activates_default(true)
            .build();
        place.set_activates_default(true);
        let list = gtk::ListBox::builder()
            .selection_mode(gtk::SelectionMode::None)
            .css_classes(["boxed-list"])
            .build();
        list.append(&place);
        list.append(&name);
        // What was understood, or why nothing was.
        let hint = gtk::Label::builder()
            .label(location_hint("", None))
            .xalign(0.0)
            .wrap(true)
            .css_classes(["caption", "dim-label"])
            .build();
        let body = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .spacing(12)
            .margin_top(12)
            .margin_bottom(18)
            .margin_start(12)
            .margin_end(12)
            .build();
        body.append(&list);
        body.append(&hint);
        let send = gtk::Button::builder()
            .label(gettext("Send"))
            .sensitive(false)
            .css_classes(["suggested-action"])
            .build();
        let header = adw::HeaderBar::new();
        header.pack_end(&send);
        let view = adw::ToolbarView::new();
        view.add_top_bar(&header);
        view.set_content(Some(&body));
        let dialog = adw::Dialog::builder()
            .title(gettext("Send Location"))
            .content_width(400)
            .child(&view)
            .default_widget(&send)
            .build();
        place.connect_changed(glib::clone!(
            #[weak]
            send,
            #[weak]
            hint,
            move |place| {
                let text = place.text();
                let point = parse_point(&text);
                send.set_sensitive(point.is_some());
                hint.set_label(&location_hint(&text, point));
            }
        ));
        send.connect_clicked(glib::clone!(
            #[weak(rename_to = ui)]
            self,
            #[weak]
            dialog,
            #[weak]
            place,
            #[weak]
            name,
            move |_| {
                let Some((latitude, longitude)) = parse_point(&place.text()) else {
                    return;
                };
                dialog.close();
                ui.send(request::Kind::SendLocation(ipc::SendLocation {
                    account_id: account_id.clone(),
                    chat_jid: chat_jid.clone(),
                    latitude,
                    longitude,
                    name: name.text().into(),
                }));
            }
        ));
        dialog.present(Some(&self.window));
        place.grab_focus();
    }
}

fn location_hint(text: &str, point: Option<(f64, f64)>) -> String {
    match point {
        Some((latitude, longitude)) => format!("{latitude:.6}, {longitude:.6}"),
        None if text.trim().is_empty() => {
            gettext("From Google Maps, OpenStreetMap or Apple Maps, or like 19.4326, -99.1332")
        }
        None => gettext(
            "No coordinates in it. Open short links in the browser and copy the full address.",
        ),
    }
}

/// The latitude and longitude a text gives: a pair of numbers, a `geo:`
/// address, or a link of a map. Short links do not say where they lead, and
/// following them would tell the map's owner.
fn parse_point(text: &str) -> Option<(f64, f64)> {
    let text = text
        .trim()
        .replace("%2C", ",")
        .replace("%2c", ",")
        .replace("%20", " ")
        .replace('+', " ");
    if !text.starts_with("geo:") && !text.contains("://") {
        return pair(&text, ',', true);
    }
    // The place itself goes before the middle of the map on the screen.
    if let Some((_, after)) = text.rsplit_once("!3d")
        && let Some((latitude, after)) = after.split_once("!4d")
        && let Some(point) = point(latitude, leading_number(after))
    {
        return Some(point);
    }
    let query = text
        .split_once('?')
        .map_or("", |(_, q)| q)
        .split('#')
        .next()
        .unwrap_or_default();
    let value = |key: &str| {
        query
            .split('&')
            .filter_map(|p| p.split_once('='))
            .find(|(k, _)| *k == key)
            .map(|(_, v)| v)
    };
    if let (Some(latitude), Some(longitude)) = (value("mlat"), value("mlon"))
        && let Some(point) = point(latitude, longitude)
    {
        return Some(point);
    }
    for key in [
        "q",
        "query",
        "coordinate",
        "destination",
        "daddr",
        "ll",
        "center",
    ] {
        if let Some(point) = value(key).and_then(|v| pair(v, ',', true)) {
            return Some(point);
        }
    }
    // After its query, as "geo:0,0?q=" gives the point only there.
    if let Some(geo) = text.strip_prefix("geo:") {
        return pair(geo, ',', true);
    }
    if let Some(point) = text.split_once("/@").and_then(|(_, v)| pair(v, ',', false)) {
        return Some(point);
    }
    // OpenStreetMap: #map=zoom/latitude/longitude.
    let (_, map) = text.split_once("#map=")?;
    pair(map.split_once('/')?.1, '/', false)
}

/// Two numbers with a separator between them. With `whole`, only a label in
/// parentheses, parameters or a zoom may follow; without it, anything.
fn pair(text: &str, separator: char, whole: bool) -> Option<(f64, f64)> {
    let (latitude, rest) = text.split_once(separator)?;
    let rest = rest.trim_start();
    let longitude = leading_number(rest);
    let after = rest[longitude.len()..].trim_start();
    if whole && !after.is_empty() && !after.starts_with(['(', ';', '?']) {
        return None;
    }
    point(latitude, longitude)
}

fn leading_number(text: &str) -> &str {
    let end = text
        .find(|c: char| !c.is_ascii_digit() && c != '.' && c != '-')
        .unwrap_or(text.len());
    &text[..end]
}

/// Coordinates on Earth, or nothing.
fn point(latitude: &str, longitude: &str) -> Option<(f64, f64)> {
    let (latitude, longitude): (f64, f64) = (
        latitude.trim().parse().ok()?,
        longitude.trim().parse().ok()?,
    );
    ((-90.0..=90.0).contains(&latitude) && (-180.0..=180.0).contains(&longitude))
        .then_some((latitude, longitude))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn points_are_read_from_links_and_coordinates() {
        let here = Some((19.4326, -99.1332));
        for text in [
            "19.4326, -99.1332",
            " 19.4326,-99.1332 ",
            "geo:19.4326,-99.1332?z=17",
            "geo:19.4326,-99.1332;u=35",
            "geo:0,0?q=19.4326,-99.1332(Café)",
            "https://www.google.com/maps/@19.4326,-99.1332,17z",
            "https://www.google.com/maps/place/X/@1,2,17z/data=!3m1!4b1!4m6!3m5!1s0x0:0x0!8m2!3d19.4326!4d-99.1332!16s",
            "https://maps.google.com/?q=19.4326,-99.1332",
            "https://www.google.com/maps/search/?api=1&query=19.4326%2C-99.1332",
            "https://www.google.com/maps?q=19.4326,+-99.1332&z=3",
            "https://www.openstreetmap.org/?mlat=19.4326&mlon=-99.1332#map=17/1/2",
            "https://www.openstreetmap.org/#map=17/19.4326/-99.1332",
            "https://maps.apple.com/?ll=19.4326,-99.1332&q=Caf%C3%A9",
        ] {
            assert_eq!(parse_point(text), here, "{text}");
        }
    }

    #[test]
    fn anything_else_is_not_a_point() {
        for text in [
            "",
            "Café Central",
            "19.4326",
            "19,4326, -99,1332",
            "91, 0",
            "0, 181",
            "NaN, 1",
            "inf, 1",
            "1, 2 and 3",
            "https://maps.app.goo.gl/AbCdEf123",
            "https://example.org/?q=café,1",
            "https://www.openstreetmap.org/#map=17",
        ] {
            assert_eq!(parse_point(text), None, "{text}");
        }
    }
}
