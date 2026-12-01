//! The preview shown before sending a file.

use super::editor::{Canvas, EDIT_SIDE, EditTools, FILL, save_edit};
use super::*;
use gettextrs::gettext;
use std::io::Read;

/// Largest size of the image in the preview, in pixels.
const PREVIEW_WIDTH: i32 = 480;
const PREVIEW_HEIGHT: i32 = 360;
/// Side of a file's thumbnail in the strip under the preview.
const STRIP_THUMB: i32 = 56;

/// What a file goes as, which decides how its preview looks.
#[derive(Clone, Copy, PartialEq)]
enum Kind {
    Photo,
    Video,
    Document,
}

impl Kind {
    fn of(path: &str, as_document: bool) -> Self {
        // As a document, a photo or video goes as a file, like any other.
        if !as_document && (is_photo(path) || is_webp(path)) {
            Kind::Photo
        } else if !as_document && is_video(path) {
            Kind::Video
        } else {
            Kind::Document
        }
    }
}

/// A file waiting in the preview, with the caption typed for it.
struct Item {
    path: String,
    caption: String,
    /// The photo as the editor shows it, once decoded; what the user does to
    /// it with the tools stays here until the file is sent.
    canvas: Option<Canvas>,
    /// The photo is being decoded for the editor.
    loading: bool,
}

/// The preview of the files about to be sent: the chosen one in full, a
/// caption field for it, and when there are several, a strip to move
/// between them.
struct Preview {
    ui: std::rc::Weak<Window>,
    items: RefCell<Vec<Item>>,
    current: Cell<usize>,
    as_document: bool,
    stage: gtk::Box,
    caption: gtk::Entry,
    strip: gtk::Box,
    strip_scroll: gtk::ScrolledWindow,
    /// Crop, draw and write on the photo on show.
    tools: Rc<EditTools>,
    header: adw::HeaderBar,
    dialog: adw::Dialog,
    /// The first frame of each video, once GTK has decoded it; `None` for one
    /// it could not.
    frames: RefCell<std::collections::HashMap<String, Option<gdk::Texture>>>,
    /// The player of the video on show, stopped when the preview closes.
    video: RefCell<Option<gtk::Video>>,
}

impl Window {
    /// Shows a chosen file over the conversation, with a caption field.
    /// Nothing is sent until the user presses Send; Escape discards it.
    pub(super) fn preview_file(self: &Rc<Self>, path: &str, as_document: bool) {
        self.preview_files(vec![path.to_owned()], as_document);
    }

    /// Shows several files in one preview, each with its own caption.
    pub(super) fn preview_files(self: &Rc<Self>, paths: Vec<String>, as_document: bool) {
        if paths.is_empty() {
            return;
        }
        // Whatever was typed before choosing the file becomes its caption.
        let buffer = self.composer.buffer();
        let (start, end) = buffer.bounds();
        let typed = buffer.text(&start, &end, false).trim().to_owned();
        let items = paths
            .into_iter()
            .enumerate()
            .map(|(i, path)| Item {
                path,
                caption: if i == 0 { typed.clone() } else { String::new() },
                canvas: None,
                loading: false,
            })
            .collect();
        let caption = gtk::Entry::builder()
            .placeholder_text(gettext("Add a caption"))
            .hexpand(true)
            .build();
        let send = gtk::Button::builder()
            .icon_name("wassup-send-symbolic")
            .tooltip_text(gettext("Send"))
            .css_classes(["circular", "suggested-action"])
            .build();
        let bottom = gtk::Box::builder()
            .spacing(6)
            .margin_top(6)
            .margin_bottom(12)
            .margin_start(12)
            .margin_end(12)
            .build();
        bottom.append(&caption);
        bottom.append(&send);
        let stage = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .margin_start(12)
            .margin_end(12)
            .vexpand(true)
            .build();
        let strip = gtk::Box::builder().spacing(6).build();
        let strip_scroll = gtk::ScrolledWindow::builder()
            .child(&strip)
            .vscrollbar_policy(gtk::PolicyType::Never)
            .margin_start(12)
            .margin_end(12)
            .build();
        let tools = EditTools::new(false);
        let view = adw::ToolbarView::new();
        let header = adw::HeaderBar::new();
        header.pack_start(&tools.undo);
        header.pack_start(&tools.redo);
        view.add_top_bar(&header);
        view.add_top_bar(&tools.options);
        view.set_content(Some(&stage));
        view.add_bottom_bar(&strip_scroll);
        view.add_bottom_bar(&bottom);
        let dialog = adw::Dialog::builder()
            .content_width(FILL)
            .content_height(FILL)
            .child(&view)
            .build();
        let preview = Rc::new(Preview {
            ui: Rc::downgrade(self),
            items: RefCell::new(items),
            current: Cell::new(0),
            as_document,
            stage,
            caption: caption.clone(),
            strip,
            strip_scroll,
            tools: tools.clone(),
            header,
            dialog: dialog.clone(),
            frames: RefCell::default(),
            video: RefCell::default(),
        });
        dialog.connect_closed(glib::clone!(
            #[weak]
            preview,
            move |_| preview.release()
        ));
        caption.connect_changed(glib::clone!(
            #[weak]
            preview,
            move |entry| {
                let at = preview.current.get();
                if let Some(item) = preview.items.borrow_mut().get_mut(at) {
                    item.caption = entry.text().to_string();
                }
            }
        ));
        send.connect_clicked(glib::clone!(
            #[strong]
            preview,
            move |_| preview.send()
        ));
        caption.connect_activate(glib::clone!(
            #[strong]
            preview,
            move |_| preview.send()
        ));
        preview.refresh();
        dialog.present(Some(&self.window));
        caption.grab_focus();
    }

    /// Takes what the clipboard holds as an attachment, as WhatsApp Web does:
    /// files copied from the file manager, or an image. Text is left to the
    /// composer's own paste.
    pub(super) fn connect_paste(self: &Rc<Self>) {
        // Outside the macro, where the translation tools find it.
        let failed = gettext("Couldn't paste from the clipboard");
        self.composer.connect_paste_clipboard(glib::clone!(
            #[weak(rename_to = ui)]
            self,
            #[strong]
            failed,
            move |composer| {
                let clipboard = composer.clipboard();
                let formats = clipboard.formats();
                let files = formats.contains_type(gdk::FileList::static_type());
                if !files && !formats.contains_type(gdk::Texture::static_type()) {
                    return;
                }
                composer.stop_signal_emission_by_name("paste-clipboard");
                let failed = failed.clone();
                glib::spawn_future_local(async move {
                    let paths = if files {
                        pasted_files(&clipboard).await
                    } else {
                        pasted_image(&clipboard).await
                    };
                    if paths.is_empty() {
                        ui.toast(&failed);
                    } else {
                        ui.preview_files(paths, false);
                    }
                });
            }
        ));
    }
}

/// The files the clipboard holds, leaving out folders.
async fn pasted_files(clipboard: &gdk::Clipboard) -> Vec<String> {
    let Ok(value) = clipboard
        .read_value_future(gdk::FileList::static_type(), glib::Priority::DEFAULT)
        .await
    else {
        return Vec::new();
    };
    value
        .get::<gdk::FileList>()
        .map(|list| {
            list.files()
                .iter()
                .filter_map(|file| file.path())
                .filter(|path| path.is_file())
                .map(|path| path.to_string_lossy().into_owned())
                .collect()
        })
        .unwrap_or_default()
}

/// The image the clipboard holds, written as a PNG where the daemon can read
/// it. The folder is cleared when Wassup starts.
async fn pasted_image(clipboard: &gdk::Clipboard) -> Vec<String> {
    let Ok(Some(texture)) = clipboard.read_texture_future().await else {
        return Vec::new();
    };
    let dir = outgoing_dir();
    let file = dir.join(format!("pasted-{}.png", glib::monotonic_time()));
    let saved = std::fs::DirBuilder::new()
        .recursive(true)
        .mode(0o700)
        .create(&dir)
        .map_err(|e| e.to_string())
        .and_then(|_| texture.save_to_png(&file).map_err(|e| e.to_string()));
    match saved {
        Ok(()) => vec![file.to_string_lossy().into_owned()],
        Err(_) => Vec::new(),
    }
}

impl Preview {
    /// Redraws everything that depends on the files and the chosen one.
    fn refresh(self: &Rc<Self>) {
        let Some(ui) = self.ui.upgrade() else { return };
        let (paths, at) = {
            let items = self.items.borrow();
            let paths: Vec<String> = items.iter().map(|i| i.path.clone()).collect();
            (paths, self.current.get().min(items.len().saturating_sub(1)))
        };
        self.current.set(at);
        let kind = Kind::of(&paths[at], self.as_document);
        self.dialog.set_title(&if paths.len() > 1 {
            gettext("Send Files")
        } else {
            match kind {
                Kind::Photo => gettext("Send Photo"),
                Kind::Video => gettext("Send Video"),
                Kind::Document => gettext("Send Document"),
            }
        });
        // Moving to another file stops the video that was playing.
        if let Some(video) = self.video.take() {
            video.set_media_stream(None::<&gtk::MediaStream>);
        }
        while let Some(child) = self.stage.first_child() {
            self.stage.remove(&child);
        }
        let canvas = self.items.borrow()[at].canvas.clone();
        // The tools take the place of the title while a photo can be edited.
        self.tools.undo.set_visible(canvas.is_some());
        self.tools.redo.set_visible(canvas.is_some());
        self.header
            .set_title_widget(canvas.is_some().then_some(&self.tools.tools));
        if canvas.is_none() {
            self.tools.options.set_reveal_child(false);
        }
        self.stage.append(&match (kind, canvas) {
            (Kind::Video, _) => self.video_view(&paths[at]),
            // The photo with its tools, once it is decoded.
            (Kind::Photo, Some(canvas)) => {
                self.tools.attach(&canvas);
                canvas.upcast()
            }
            (Kind::Photo, None) => {
                self.load_canvas(at);
                preview_of(&ui, &paths[at], kind)
            }
            _ => preview_of(&ui, &paths[at], kind),
        });
        let caption = self.items.borrow()[at].caption.clone();
        if self.caption.text() != caption {
            self.caption.set_text(&caption);
            self.caption.set_position(-1);
        }
        while let Some(child) = self.strip.first_child() {
            self.strip.remove(&child);
        }
        self.strip_scroll.set_visible(paths.len() > 1);
        if paths.len() > 1 {
            for (i, path) in paths.iter().enumerate() {
                self.strip.append(&self.thumbnail(&ui, i, path, i == at));
            }
        }
    }

    /// Gives `show` the first frame of a video once it is decoded, or `None`
    /// if it cannot be. Each video is decoded once.
    fn with_frame(
        self: &Rc<Self>,
        ui: &Rc<Window>,
        path: &str,
        show: impl Fn(Option<&gdk::Texture>) + 'static,
    ) {
        if let Some(cached) = self.frames.borrow().get(path) {
            return show(cached.as_ref());
        }
        let (preview, ui, path) = (self.clone(), ui.clone(), path.to_owned());
        glib::spawn_future_local(async move {
            let texture = ui.video_texture(&path, f64::from(PREVIEW_WIDTH)).await;
            preview.frames.borrow_mut().insert(path, texture.clone());
            show(texture.as_ref());
        });
    }

    /// The big view of a video: a player, so the user can watch it and be
    /// sure it is the right one; its card if GTK cannot open it.
    fn video_view(self: &Rc<Self>, path: &str) -> gtk::Widget {
        let video = gtk::Video::builder()
            .vexpand(true)
            .height_request(PREVIEW_HEIGHT)
            .css_classes(["media"])
            .build();
        video.update_property(&[gtk::accessible::Property::Label(&gettext("Video"))]);
        video.set_file(Some(&gio::File::for_path(path)));
        let view = gtk::Box::new(gtk::Orientation::Vertical, 0);
        view.set_vexpand(true);
        view.append(&video);
        if let Some(stream) = video.media_stream() {
            let (view, file) = (view.downgrade(), path.to_owned());
            stream.connect_error_notify(move |stream| {
                if stream.error().is_none() {
                    return;
                }
                if let Some(view) = view.upgrade() {
                    while let Some(child) = view.first_child() {
                        view.remove(&child);
                    }
                    view.append(&document_card(&file, true));
                }
            });
        }
        self.video.replace(Some(video));
        view.upcast()
    }

    /// Lets go of what the preview holds when it closes: the player, the
    /// frames and the widgets, which refer back to the preview.
    fn release(&self) {
        if let Some(video) = self.video.take() {
            video.set_media_stream(None::<&gtk::MediaStream>);
        }
        self.frames.borrow_mut().clear();
        for item in self.items.borrow_mut().iter_mut() {
            item.canvas = None;
        }
        self.dialog.set_child(None::<&gtk::Widget>);
    }

    /// A file's thumbnail in the strip: pressing it shows the file, and its
    /// corner button takes the file out.
    fn thumbnail(
        self: &Rc<Self>,
        ui: &Rc<Window>,
        i: usize,
        path: &str,
        chosen: bool,
    ) -> gtk::Overlay {
        let kind = Kind::of(path, self.as_document);
        let content: gtk::Widget = if kind == Kind::Video {
            // Its first frame once decoded; the icon until then.
            let picture = gtk::Picture::builder()
                .content_fit(gtk::ContentFit::Cover)
                .width_request(STRIP_THUMB)
                .height_request(STRIP_THUMB)
                .overflow(gtk::Overflow::Hidden)
                .build();
            let icon = gtk::Image::builder()
                .icon_name("wassup-media-symbolic")
                .pixel_size(24)
                .build();
            let overlay = gtk::Overlay::builder().child(&picture).build();
            overlay.add_overlay(&icon);
            let (picture, icon) = (picture.downgrade(), icon.downgrade());
            self.with_frame(ui, path, move |texture| {
                if let (Some(texture), Some(picture), Some(icon)) =
                    (texture, picture.upgrade(), icon.upgrade())
                {
                    picture.set_paintable(Some(texture));
                    icon.set_visible(false);
                }
            });
            overlay.upcast()
        } else if kind == Kind::Photo {
            let picture = gtk::Picture::builder()
                .content_fit(gtk::ContentFit::Cover)
                .width_request(STRIP_THUMB)
                .height_request(STRIP_THUMB)
                .overflow(gtk::Overflow::Hidden)
                .build();
            let weak = picture.downgrade();
            let scale = ui.window.scale_factor().max(1);
            load_texture(path, STRIP_THUMB, STRIP_THUMB, scale, move |texture| {
                if let Some(picture) = weak.upgrade() {
                    picture.set_paintable(Some(&texture));
                }
            });
            picture.upcast()
        } else {
            gtk::Image::builder()
                .icon_name(if kind == Kind::Video {
                    "wassup-media-symbolic"
                } else {
                    "wassup-document-symbolic"
                })
                .pixel_size(24)
                .width_request(STRIP_THUMB)
                .height_request(STRIP_THUMB)
                .build()
                .upcast()
        };
        let name = std::path::Path::new(path)
            .file_name()
            .map(|n| n.to_string_lossy().into_owned())
            .unwrap_or_default();
        let button = gtk::Button::builder()
            .child(&content)
            .css_classes(["flat", "preview-thumb"])
            .tooltip_text(&name)
            .build();
        if chosen {
            button.add_css_class("chosen");
        }
        button.connect_clicked(glib::clone!(
            #[strong(rename_to = preview)]
            self,
            move |_| {
                preview.current.set(i);
                preview.refresh();
            }
        ));
        let remove = gtk::Button::builder()
            .icon_name("wassup-close-symbolic")
            .halign(gtk::Align::End)
            .valign(gtk::Align::Start)
            .css_classes(["circular", "osd"])
            .tooltip_text(gettext("Remove"))
            .build();
        remove.connect_clicked(glib::clone!(
            #[strong(rename_to = preview)]
            self,
            move |_| preview.remove(i)
        ));
        let cell = gtk::Overlay::new();
        cell.set_child(Some(&button));
        cell.add_overlay(&remove);
        cell
    }

    /// Decodes a photo for the editor; the preview shows it when it is ready.
    fn load_canvas(self: &Rc<Self>, at: usize) {
        let path = {
            let mut items = self.items.borrow_mut();
            let Some(item) = items.get_mut(at).filter(|i| !i.loading) else {
                return;
            };
            item.loading = true;
            item.path.clone()
        };
        let preview = self.clone();
        glib::spawn_future_local(async move {
            let texture = decode_texture(&path, EDIT_SIDE, EDIT_SIDE).await;
            let shown = {
                let mut items = preview.items.borrow_mut();
                let Some(item) = items.get_mut(at).filter(|i| i.path == path) else {
                    return;
                };
                item.loading = false;
                item.canvas = texture.map(Canvas::new);
                item.canvas.is_some() && preview.current.get() == at
            };
            if shown {
                preview.refresh();
            }
        });
    }

    /// Takes a file out; the preview closes when none is left.
    fn remove(self: &Rc<Self>, i: usize) {
        let empty = {
            let mut items = self.items.borrow_mut();
            if i < items.len() {
                items.remove(i);
            }
            items.is_empty()
        };
        if empty {
            self.dialog.close();
        } else {
            if self.current.get() >= i && self.current.get() > 0 {
                self.current.set(self.current.get() - 1);
            }
            self.refresh();
        }
    }

    /// Sends every file with its caption, in order. A video goes with a
    /// frame of its own as thumbnail.
    fn send(self: &Rc<Self>) {
        let Some(ui) = self.ui.upgrade() else { return };
        // A photo the user edited goes as the edited copy.
        let files: Vec<(String, String)> = self
            .items
            .borrow()
            .iter()
            .map(|i| {
                // The daemon sends JPEG and PNG as photos, so a WebP photo goes as
                // a PNG made by the editor, edited or not.
                let convert = is_webp(&i.path);
                let path = i
                    .canvas
                    .as_ref()
                    .filter(|c| convert || c.is_edited())
                    .and_then(save_edit)
                    .unwrap_or_else(|| i.path.clone());
                (path, i.caption.trim().to_owned())
            })
            .collect();
        let as_document = self.as_document;
        self.dialog.close();
        glib::spawn_future_local(async move {
            let mut sent = false;
            for (path, caption) in files {
                let frame = if Kind::of(&path, as_document) == Kind::Video {
                    ui.video_frame(&path).await.unwrap_or_default()
                } else {
                    String::new()
                };
                sent |= ui.send_file(Outgoing {
                    path: &path,
                    caption: &caption,
                    as_document,
                    thumbnail: &frame,
                    ..Default::default()
                });
            }
            if sent {
                ui.composer.buffer().set_text("");
            }
        });
    }
}

/// The big view of a file: the photo itself, or its card.
fn preview_of(ui: &Rc<Window>, path: &str, kind: Kind) -> gtk::Widget {
    if kind == Kind::Photo {
        let picture = gtk::Picture::builder()
            .content_fit(gtk::ContentFit::Contain)
            .vexpand(true)
            .height_request(PREVIEW_HEIGHT)
            .css_classes(["media"])
            .build();
        picture.update_property(&[gtk::accessible::Property::Label(&gettext("Photo"))]);
        let weak = picture.downgrade();
        let scale = ui.window.scale_factor().max(1);
        load_texture(path, PREVIEW_WIDTH, PREVIEW_HEIGHT, scale, move |texture| {
            if let Some(picture) = weak.upgrade() {
                picture.set_paintable(Some(&texture));
            }
        });
        picture.upcast()
    } else {
        document_card(path, kind == Kind::Video).upcast()
    }
}

/// A file's icon, name and size, as for a document in a message.
fn document_card(path: &str, video: bool) -> gtk::Box {
    let file = std::path::Path::new(path);
    let name = gtk::Label::builder()
        .label(
            file.file_name()
                .map(|n| n.to_string_lossy())
                .unwrap_or_default(),
        )
        .xalign(0.0)
        .ellipsize(gtk::pango::EllipsizeMode::Middle)
        .css_classes(["heading"])
        .build();
    let size = gtk::Label::builder()
        .label(glib::format_size(file.metadata().map_or(0, |m| m.len())))
        .xalign(0.0)
        .css_classes(["caption", "dim-label"])
        .build();
    let labels = gtk::Box::new(gtk::Orientation::Vertical, 2);
    labels.append(&name);
    labels.append(&size);
    let card = gtk::Box::builder()
        .spacing(10)
        .margin_top(24)
        .margin_bottom(24)
        .halign(gtk::Align::Center)
        .valign(gtk::Align::Center)
        .vexpand(true)
        .css_classes(["document"])
        .build();
    card.append(
        &gtk::Image::builder()
            .icon_name(if video {
                "wassup-media-symbolic"
            } else {
                "wassup-document-symbolic"
            })
            .pixel_size(32)
            .build(),
    );
    card.append(&labels);
    card
}

/// Whether the daemon will send the file as a photo: JPEG and PNG, told
/// by their content as the daemon does, not by the name.
fn is_photo(path: &str) -> bool {
    let mut head = [0; 8];
    let read = std::fs::File::open(path).and_then(|mut f| f.read(&mut head));
    read.is_ok_and(|n| {
        head[..n].starts_with(b"\xff\xd8\xff") || head[..n].starts_with(b"\x89PNG\r\n\x1a\n")
    })
}

/// Whether the file is a WebP image, told by its content.
fn is_webp(path: &str) -> bool {
    let mut head = [0; 12];
    let read = std::fs::File::open(path).and_then(|mut f| f.read(&mut head));
    read.is_ok_and(|n| n == 12 && &head[..4] == b"RIFF" && &head[8..] == b"WEBP")
}

/// Whether the daemon will send the file as a video: an MP4 file, by the
/// same rule as Go's http.DetectContentType, which the daemon uses.
fn is_video(path: &str) -> bool {
    let mut head = Vec::with_capacity(512);
    let read = std::fs::File::open(path).and_then(|f| f.take(512).read_to_end(&mut head));
    if read.is_err() || head.len() < 12 || &head[4..8] != b"ftyp" {
        return false;
    }
    let size = u32::from_be_bytes([head[0], head[1], head[2], head[3]]) as usize;
    if size > head.len() || !size.is_multiple_of(4) {
        return false;
    }
    // Major brand, then compatible brands; the minor version at 12 is skipped.
    (8..size)
        .step_by(4)
        .filter(|&at| at != 12)
        .any(|at| head[at..].starts_with(b"mp4"))
}

#[cfg(test)]
mod tests {
    use super::{is_photo, is_video, is_webp};

    #[test]
    fn photos_are_told_by_content() {
        let dir = std::env::temp_dir().join(format!("wassup-preview-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let write = |name: &str, data: &[u8]| {
            let path = dir.join(name);
            std::fs::write(&path, data).unwrap();
            path.to_string_lossy().into_owned()
        };
        assert!(is_photo(&write("a.bin", b"\xff\xd8\xff\xe0rest")));
        assert!(is_photo(&write("b", b"\x89PNG\r\n\x1a\nrest")));
        assert!(!is_photo(&write("c.jpg", b"%PDF-1.7")));
        let webp = write("d.webp", b"RIFF\x10\0\0\0WEBPVP8 rest");
        assert!(is_webp(&webp) && !is_photo(&webp));
        assert!(!is_webp(&write("e.webp", b"RIFF\x10\0\0\0WAVEfmt ")));
        assert!(!is_webp(&write("f", b"short")));
        assert!(!is_photo(&dir.join("missing").to_string_lossy()));
        let mp4 = write("d.mov", b"\0\0\0\x18ftypisom\0\0\x02\0mp41isommore");
        assert!(is_video(&mp4) && !is_photo(&mp4));
        assert!(!is_video(&write(
            "e.mp4",
            b"\0\0\0\x14ftypqt  \0\0\0\0qt  "
        )));
        assert!(!is_video(&write("f.mp4", b"short")));
        std::fs::remove_dir_all(dir).unwrap();
    }
}
