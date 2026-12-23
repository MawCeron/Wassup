//! The sticker picker and sending stickers.

use std::collections::HashMap;

use super::*;
use gettextrs::gettext;

impl Window {
    pub(super) fn show_stickers(self: &Rc<Self>, stickers: Vec<ipc::Sticker>) {
        for (heading, grid) in &self.sticker_sections {
            while let Some(child) = grid.first_child() {
                grid.remove(&child);
            }
            heading.set_visible(false);
        }
        self.sticker_pictures.borrow_mut().clear();
        THUMB_PATHS.with(|p| p.borrow_mut().clear());
        self.sticker_empty.set_visible(stickers.is_empty());
        let account_id = self
            .account
            .borrow()
            .as_ref()
            .map(|a| a.id.clone())
            .unwrap_or_default();
        for sticker in stickers {
            if sticker.path.is_empty()
                && self.failed_stickers.borrow().contains(&sticker.message_id)
            {
                continue;
            }
            // Recent stickers first, favorites second.
            let section = usize::from(!sticker.favorite_id.is_empty());
            let picture = gtk::Picture::builder()
                .content_fit(gtk::ContentFit::Contain)
                .width_request(STICKER_THUMB)
                .height_request(STICKER_THUMB)
                .css_classes(["sticker-image"])
                .overflow(gtk::Overflow::Hidden)
                .build();
            let face = gtk::Overlay::builder().child(&picture).build();
            if sticker.sound {
                // Not the speaker of the messages: this only tells, it plays nothing.
                face.add_overlay(
                    &gtk::Image::builder()
                        .icon_name("wassup-waveform-symbolic")
                        .pixel_size(16)
                        .halign(gtk::Align::End)
                        .valign(gtk::Align::Start)
                        .css_classes(["osd", "sound-mark"])
                        .build(),
                );
            }
            let button = gtk::Button::builder()
                .child(&face)
                .css_classes(["flat"])
                .build();
            let label = if sticker.sound {
                gettext("Send Sticker with Sound")
            } else {
                gettext("Send Sticker")
            };
            button.update_property(&[gtk::accessible::Property::Label(&label)]);
            if sticker.path.is_empty() {
                self.sticker_pictures
                    .borrow_mut()
                    .insert(sticker.message_id.clone(), picture.downgrade());
                if self
                    .media_requested
                    .borrow_mut()
                    .insert(sticker.message_id.clone())
                {
                    self.send(request::Kind::DownloadMedia(ipc::DownloadMedia {
                        account_id: account_id.clone(),
                        chat_jid: sticker.chat_jid.clone(),
                        message_id: sticker.message_id.clone(),
                    }));
                }
            } else {
                show_thumb(&picture, &sticker.path);
            }
            // An animated sticker moves while the pointer is over it.
            let hover = gtk::EventControllerMotion::new();
            hover.connect_enter(glib::clone!(
                #[weak]
                picture,
                move |_, _, _| play_thumb(&picture)
            ));
            hover.connect_leave(glib::clone!(
                #[weak]
                picture,
                move |_| stop_thumb(&picture)
            ));
            button.add_controller(hover);
            button.connect_clicked(glib::clone!(
                #[weak(rename_to = ui)]
                self,
                move |_| ui.send_sticker(&sticker)
            ));
            let (heading, grid) = &self.sticker_sections[section];
            // The recent stickers need no heading.
            heading.set_visible(section == 1);
            grid.append(&button);
        }
        // "Create" takes the first place of the recent stickers.
        self.sticker_sections[0].1.insert(&self.create_tile(), 0);
    }

    /// The tile that starts the sticker grid, to make a sticker from an image or a video.
    fn create_tile(self: &Rc<Self>) -> gtk::Button {
        let tile = gtk::Button::builder()
            .child(
                &gtk::Image::builder()
                    .icon_name("wassup-add-sticker-symbolic")
                    .pixel_size(32)
                    .build(),
            )
            .width_request(STICKER_THUMB)
            .height_request(STICKER_THUMB)
            .css_classes(["flat"])
            .tooltip_text(gettext("Create from Image or Video…"))
            .build();
        tile.update_property(&[gtk::accessible::Property::Label(&gettext(
            "Create from Image or Video…",
        ))]);
        tile.connect_clicked(glib::clone!(
            #[weak(rename_to = ui)]
            self,
            move |_| ui.choose_sticker_source()
        ));
        tile
    }

    pub(super) fn choose_sticker_source(self: &Rc<Self>) {
        self.sticker_popover.popdown();
        let images = gtk::FileFilter::new();
        images.set_name(Some(&gettext("Images and Videos")));
        images.add_mime_type("image/*");
        images.add_mime_type("video/*");
        let filters = gio::ListStore::new::<gtk::FileFilter>();
        filters.append(&images);
        let dialog = gtk::FileDialog::builder()
            .title(gettext("Create a Sticker"))
            .modal(true)
            .filters(&filters)
            .build();
        let ui = Rc::downgrade(self);
        dialog.open(
            Some(&self.window),
            None::<&gio::Cancellable>,
            move |result| {
                if let (Some(ui), Some(path)) = (ui.upgrade(), result.ok().and_then(|f| f.path())) {
                    let kind = gio::content_type_guess(Some(&path), None::<&[u8]>).0;
                    if gio::content_type_is_mime_type(&kind, "video/*") {
                        ui.sticker_from_video(path);
                    } else {
                        ui.edit_sticker(&path.to_string_lossy());
                    }
                }
            },
        );
    }

    pub(super) fn sticker_failed(&self, reason: &str) {
        // TRANSLATORS: {} is the reason.
        self.toast(&gettext("Couldn't make a sticker: {}").replace("{}", reason));
    }

    /// Sends a sticker just made to the open chat, with its sound, if any, and
    /// the sound's waveform.
    pub(super) fn send_new_sticker(
        &self,
        webp: &[u8],
        sound: Option<(std::path::PathBuf, Vec<u8>)>,
    ) {
        let Some((account_id, chat_jid)) = self.open_ids() else {
            return;
        };
        // The daemon reads the file from disk; media never goes over the socket.
        let written = new_file("webp").and_then(|f| {
            std::fs::write(&f, webp)
                .map(|_| f)
                .map_err(|e| e.to_string())
        });
        let file = match written {
            Ok(file) => file,
            Err(e) => return self.sticker_failed(&e),
        };
        let (sound, waveform) = sound.unzip();
        let request = request::Kind::SendMedia(ipc::SendMedia {
            account_id,
            chat_jid,
            path: file.to_string_lossy().into_owned(),
            caption: String::new(),
            as_sticker: true,
            as_document: false,
            voice_note: false,
            as_gif: false,
            thumbnail_path: String::new(),
            waveform: waveform.unwrap_or_default(),
            sound_path: sound
                .as_ref()
                .map(|f| f.to_string_lossy().into_owned())
                .unwrap_or_default(),
        });
        let files: Vec<_> = std::iter::once(file).chain(sound).collect();
        match self.send(request) {
            Some(id) => {
                let toast = adw::Toast::builder()
                    .title(gettext("Sending sticker…"))
                    .timeout(0)
                    .build();
                self.toasts.add_toast(toast.clone());
                self.uploads.borrow_mut().insert(id, toast);
                self.sticker_files.borrow_mut().insert(id, files);
            }
            None => {
                for file in files {
                    std::fs::remove_file(file).ok();
                }
            }
        }
    }

    /// The menu of a sticker in the conversation: add it to the favorites, or
    /// take it out if it is one.
    pub(super) fn sticker_menu(self: &Rc<Self>, anchor: &gtk::Widget, msg: &ipc::Message) {
        let favorite = msg.media.as_ref().is_some_and(|m| m.favorite);
        let toggle = gtk::Button::builder()
            .child(
                &adw::ButtonContent::builder()
                    .icon_name(if favorite {
                        "wassup-star-outline-symbolic"
                    } else {
                        "wassup-star-symbolic"
                    })
                    .label(if favorite {
                        gettext("Remove from Favorites")
                    } else {
                        gettext("Add to Favorites")
                    })
                    .halign(gtk::Align::Start)
                    .build(),
            )
            .css_classes(["flat"])
            .build();
        let popover = gtk::Popover::builder().child(&toggle).build();
        toggle.connect_clicked(glib::clone!(
            #[weak(rename_to = ui)]
            self,
            #[weak]
            popover,
            #[strong]
            msg,
            move |_| {
                popover.popdown();
                ui.set_favorite(&msg, !favorite);
            }
        ));
        popover.set_parent(anchor);
        // A popover lives on its parent until removed.
        popover.connect_closed(|popover| {
            let popover = popover.clone();
            glib::idle_add_local_once(move || popover.unparent());
        });
        popover.popup();
    }

    fn set_favorite(&self, msg: &ipc::Message, favorite: bool) {
        let Some((account_id, chat_jid)) = self.open_ids() else {
            return;
        };
        let id = self.send(request::Kind::SetFavoriteSticker(ipc::SetFavoriteSticker {
            account_id,
            chat_jid,
            message_id: msg.id.clone(),
            favorite,
        }));
        if let Some(id) = id {
            self.favorite_requests
                .borrow_mut()
                .insert(id, (msg.id.clone(), favorite));
        }
    }

    /// The daemon's answer to a request to add or remove a favorite.
    pub(super) fn favorite_answered(
        &self,
        message_id: &str,
        favorite: bool,
        answer: Option<event::Kind>,
    ) {
        match answer {
            Some(event::Kind::Ack(_)) => {
                // The next menu of this sticker offers the opposite.
                for pos in 0..self.messages.n_items() {
                    let item = self
                        .messages
                        .item(pos)
                        .and_downcast::<glib::BoxedAnyObject>();
                    if let Some(item) = item {
                        let mut msg = item.borrow_mut::<ipc::Message>();
                        if msg.id == message_id {
                            if let Some(media) = msg.media.as_mut() {
                                media.favorite = favorite;
                            }
                            break;
                        }
                    }
                }
                self.toast(&if favorite {
                    gettext("Added to Favorites")
                } else {
                    gettext("Removed from Favorites")
                });
            }
            Some(event::Kind::Error(e)) => {
                // The daemon's errors are lowercase, Go style.
                let mut chars = e.message.chars();
                let message = chars
                    .next()
                    .map(|c| c.to_uppercase().chain(chars).collect::<String>())
                    .unwrap_or_default();
                self.toast(&message);
            }
            _ => {}
        }
    }

    pub(super) fn send_sticker(&self, sticker: &ipc::Sticker) {
        self.sticker_popover.popdown();
        let Some((account_id, chat_jid)) = self.open_ids() else {
            return;
        };
        self.send(request::Kind::SendSticker(ipc::SendSticker {
            account_id,
            chat_jid,
            source_chat_jid: sticker.chat_jid.clone(),
            source_message_id: sticker.message_id.clone(),
            favorite_id: sticker.favorite_id.clone(),
        }));
    }
}

/// Where stickers made here wait for the daemon to send them.
pub(super) fn outgoing_dir() -> std::path::PathBuf {
    glib::user_cache_dir().join("wassup").join("outgoing")
}

/// Size of a sticker in the picker, in pixels.
pub(super) const STICKER_THUMB: i32 = 64;

thread_local! {
    /// The file shown in each thumbnail of the picker, by the picture's address.
    static THUMB_PATHS: RefCell<HashMap<usize, String>> = RefCell::default();
    /// The thumbnail the pointer is over, and the image to put back when it leaves.
    static HOVERED: RefCell<Option<(usize, Option<gdk::Paintable>)>> = const { RefCell::new(None) };
}

fn play_thumb(picture: &gtk::Picture) {
    let key = picture.as_ptr() as usize;
    let Some(path) = THUMB_PATHS.with(|p| p.borrow().get(&key).cloned()) else {
        return;
    };
    HOVERED.with(|h| *h.borrow_mut() = Some((key, picture.paintable())));
    animation::play(picture, &path, move |_| {
        HOVERED.with(|h| {
            h.borrow()
                .as_ref()
                .is_some_and(|(hovered, _)| *hovered == key)
        })
    });
}

/// Takes the image to put back when the pointer leaves thumbnail `key`, which
/// is nothing when another thumbnail, or none, is the hovered one.
fn leave<T>(hovered: &mut Option<(usize, T)>, key: usize) -> Option<T> {
    match hovered.take() {
        Some((current, still)) if current == key => Some(still),
        other => {
            *hovered = other;
            None
        }
    }
}

fn stop_thumb(picture: &gtk::Picture) {
    let key = picture.as_ptr() as usize;
    let still = HOVERED.with(|h| leave(&mut h.borrow_mut(), key));
    if let Some(still) = still {
        picture.set_paintable(still.as_ref());
    }
}

pub(super) fn show_thumb(picture: &gtk::Picture, path: &str) {
    THUMB_PATHS.with(|p| {
        p.borrow_mut()
            .insert(picture.as_ptr() as usize, path.to_owned())
    });
    let scale = picture.scale_factor().max(1);
    let picture = picture.downgrade();
    load_texture(path, STICKER_THUMB, STICKER_THUMB, scale, move |texture| {
        if let Some(picture) = picture.upgrade() {
            picture.set_paintable(Some(&texture));
        }
    });
}

/// Takes a sticker's cell out of the picker.
pub(super) fn hide_sticker(picture: &gtk::Picture) {
    if let Some(cell) = picture
        .ancestor(gtk::FlowBoxChild::static_type())
        .and_downcast::<gtk::FlowBoxChild>()
        && let Some(grid) = cell.parent().and_downcast::<gtk::FlowBox>()
    {
        grid.remove(&cell);
    }
}

#[cfg(test)]
mod tests {
    use super::leave;

    #[test]
    fn leaving_a_thumbnail_that_is_not_hovered_keeps_the_hovered_one() {
        let mut hovered = Some((2, "still"));
        assert_eq!(leave(&mut hovered, 1), None);
        assert_eq!(hovered, Some((2, "still")));
        assert_eq!(leave(&mut None::<(usize, &str)>, 1), None);
        assert_eq!(leave(&mut hovered, 2), Some("still"));
        assert_eq!(hovered, None);
    }
}
