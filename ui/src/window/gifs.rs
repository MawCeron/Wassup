//! The GIF tab of the sticker picker: GIFs from the chats, and a file of the
//! user's own, sent as GIFs.

use super::*;
use gettextrs::gettext;

/// Writes MP4 files that can start to play before they are whole.
const GIF_MUXER: [&str; 2] = ["mp4mux", "faststart=true"];

impl Window {
    pub(super) fn show_gifs(self: &Rc<Self>, gifs: Vec<ipc::Gif>) {
        while let Some(child) = self.gif_grid.first_child() {
            self.gif_grid.remove(&child);
        }
        self.gif_grid.append(&self.load_gif_tile());
        for gif in gifs {
            let picture = gtk::Picture::builder()
                .content_fit(gtk::ContentFit::Cover)
                .width_request(STICKER_THUMB)
                .height_request(STICKER_THUMB)
                .overflow(gtk::Overflow::Hidden)
                .css_classes(["sticker-image"])
                .build();
            let button = gtk::Button::builder()
                .child(&picture)
                .css_classes(["flat"])
                .build();
            button.update_property(&[gtk::accessible::Property::Label(&gettext("Send GIF"))]);
            if !gif.thumbnail_path.is_empty() {
                show_still(&picture, &gif.thumbnail_path);
            }
            // A GIF moves while the pointer is over it, if its file is here.
            if !gif.path.is_empty() {
                let hovered = Rc::new(Cell::new(false));
                let hover = gtk::EventControllerMotion::new();
                hover.connect_enter(glib::clone!(
                    #[weak]
                    picture,
                    #[strong]
                    hovered,
                    #[strong(rename_to = path)]
                    gif.path,
                    move |_, _, _| {
                        hovered.set(true);
                        let hovered = hovered.clone();
                        gif::play(&picture, &path, move |_| hovered.get());
                    }
                ));
                hover.connect_leave(glib::clone!(
                    #[weak]
                    picture,
                    #[strong(rename_to = thumbnail)]
                    gif.thumbnail_path,
                    move |_| {
                        hovered.set(false);
                        if thumbnail.is_empty() {
                            picture.set_paintable(None::<&gdk::Paintable>);
                        } else {
                            show_still(&picture, &thumbnail);
                        }
                    }
                ));
                button.add_controller(hover);
            }
            button.connect_clicked(glib::clone!(
                #[weak(rename_to = ui)]
                self,
                move |_| ui.send_gif(&gif)
            ));
            self.gif_grid.append(&button);
        }
    }

    /// The tile that starts the GIF grid, to send a video file as a GIF.
    fn load_gif_tile(self: &Rc<Self>) -> gtk::Button {
        let label = gettext("Send a GIF from a File…");
        let tile = gtk::Button::builder()
            .child(
                &gtk::Image::builder()
                    .icon_name("wassup-folder-symbolic")
                    .pixel_size(32)
                    .build(),
            )
            .width_request(STICKER_THUMB)
            .height_request(STICKER_THUMB)
            .css_classes(["flat"])
            .tooltip_text(&label)
            .build();
        tile.update_property(&[gtk::accessible::Property::Label(&label)]);
        tile.connect_clicked(glib::clone!(
            #[weak(rename_to = ui)]
            self,
            move |_| ui.choose_gif_file()
        ));
        tile
    }

    fn choose_gif_file(self: &Rc<Self>) {
        self.sticker_popover.popdown();
        let videos = gtk::FileFilter::new();
        videos.set_name(Some(&gettext("MP4 videos")));
        videos.add_mime_type("video/mp4");
        let filters = gio::ListStore::new::<gtk::FileFilter>();
        filters.append(&videos);
        let dialog = gtk::FileDialog::builder()
            .title(gettext("Send a GIF"))
            .modal(true)
            .filters(&filters)
            .build();
        let ui = Rc::downgrade(self);
        dialog.open(
            Some(&self.window),
            None::<&gio::Cancellable>,
            move |result| {
                if let (Some(ui), Some(path)) = (ui.upgrade(), result.ok().and_then(|f| f.path())) {
                    glib::spawn_future_local(async move {
                        // GIFs have no sound, so the video goes without its own.
                        let path = match without_sound(&path, &GIF_MUXER).await {
                            Ok(copy) => copy.to_string_lossy().into_owned(),
                            Err(e) => return ui.toast(&e),
                        };
                        let frame = ui.video_frame(&path).await.unwrap_or_default();
                        ui.send_file(Outgoing {
                            path: &path,
                            as_gif: true,
                            thumbnail: &frame,
                            ..Default::default()
                        });
                    });
                }
            },
        );
    }

    fn send_gif(&self, gif: &ipc::Gif) {
        self.sticker_popover.popdown();
        let Some((account_id, chat_jid)) = self.open_ids() else {
            return;
        };
        self.send(request::Kind::SendGif(ipc::SendGif {
            account_id,
            chat_jid,
            source_chat_jid: gif.chat_jid.clone(),
            source_message_id: gif.message_id.clone(),
        }));
    }
}

/// Shows a GIF's still in a picture of the grid.
fn show_still(picture: &gtk::Picture, path: &str) {
    let scale = picture.scale_factor().max(1);
    let picture = picture.downgrade();
    load_texture(path, STICKER_THUMB, STICKER_THUMB, scale, move |texture| {
        if let Some(picture) = picture.upgrade() {
            picture.set_paintable(Some(&texture));
        }
    });
}
