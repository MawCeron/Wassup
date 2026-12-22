//! The list of keyboard shortcuts.
//!
//! libadwaita has a dialog for this since 1.8, but Debian 13 has 1.7.

use super::*;
use gettextrs::gettext;

/// The keys of space-separated accelerators, as the user knows them.
fn keys(accels: &str) -> String {
    accels
        .split(' ')
        .filter_map(gtk::accelerator_parse)
        .map(|(key, modifiers)| gtk::accelerator_get_label(key, modifiers).to_string())
        .collect::<Vec<_>>()
        .join(" ")
}

impl Window {
    pub(super) fn show_shortcuts(&self) {
        let section = |title: String, items: &[(String, &str)]| {
            let group = adw::PreferencesGroup::builder().title(title).build();
            for (title, accels) in items {
                let row = adw::ActionRow::builder().title(title).build();
                row.add_suffix(
                    &gtk::Label::builder()
                        .label(keys(accels))
                        .css_classes(["dim-label"])
                        .build(),
                );
                group.add(&row);
            }
            group
        };
        let page = adw::PreferencesPage::new();
        page.add(&section(
            gettext("Chats"),
            &[
                (gettext("Search chats"), "<Control>f"),
                (gettext("Search messages"), "<Control><Shift>f"),
                (gettext("Open the next or previous chat"), "Up Down"),
                (gettext("Write in the open chat"), "Return"),
                (gettext("Back to the chat list"), "Escape"),
            ],
        ));
        page.add(&section(
            gettext("Writing"),
            &[
                (gettext("Send the message"), "Return"),
                (gettext("New line"), "<Shift>Return"),
            ],
        ));
        page.add(&section(
            gettext("General"),
            &[
                (gettext("Preferences"), "<Control>comma"),
                (gettext("Keyboard shortcuts"), "<Control>question"),
                (gettext("Close the window"), "<Control>w"),
                (gettext("Quit and stop notifications"), "<Control>q"),
            ],
        ));
        let view = adw::ToolbarView::builder().content(&page).build();
        view.add_top_bar(&adw::HeaderBar::new());
        adw::Dialog::builder()
            .title(gettext("Keyboard Shortcuts"))
            .content_width(420)
            .child(&view)
            .build()
            .present(Some(&self.window));
    }
}
