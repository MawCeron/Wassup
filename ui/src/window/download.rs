//! Saving a message's file in a folder the user picks.

use super::*;
use gettextrs::gettext;

/// Whether a message's media can be saved: photos, videos, documents and
/// audio, but not GIFs or stickers.
pub(super) fn savable(msg: &ipc::Message) -> bool {
    !msg.deleted
        && msg.media.as_ref().is_some_and(|m| {
            !m.gif
                && !matches!(
                    m.kind(),
                    ipc::MediaKind::Sticker | ipc::MediaKind::Unspecified
                )
        })
}

/// The name the save dialog starts with: a document keeps the sender's name,
/// and anything else is named after what it is and when it arrived, as
/// "Wassup_Image_261201-073200".
fn suggested_name(msg: &ipc::Message, media: &ipc::Media) -> String {
    let kind = match media.kind() {
        _ if !media.file_name.is_empty() => return media.file_name.clone(),
        ipc::MediaKind::Image => "Image",
        ipc::MediaKind::Video => "Video",
        ipc::MediaKind::Audio if media.voice_note => "VoiceNote",
        ipc::MediaKind::Audio => "Audio",
        _ => "Document",
    };
    let when = glib::DateTime::from_unix_local(msg.timestamp_ms / 1000)
        .and_then(|t| t.format("%y%m%d-%H%M%S"))
        .map(|t| t.to_string())
        .unwrap_or_default();
    format!("Wassup_{kind}_{when}")
}

/// `name` with the extension of the cached file at `path`, unless it has one.
fn with_extension(name: &str, path: &str) -> String {
    let path = std::path::Path::new(path);
    match path.extension() {
        Some(ext) if std::path::Path::new(name).extension().is_none() => {
            format!("{name}.{}", ext.to_string_lossy())
        }
        _ => name.to_owned(),
    }
}

impl Window {
    /// Saves a message's file: after downloading it to the cache if it is not
    /// there yet, and asking where to put it.
    pub(super) fn download_media(self: &Rc<Self>, msg: &ipc::Message) {
        let Some(media) = &msg.media else { return };
        let name = suggested_name(msg, media);
        if media.path.is_empty() {
            self.save_when_ready
                .borrow_mut()
                .insert(msg.id.clone(), name);
            self.request_media(msg);
        } else {
            self.ask_save(&media.path, &name);
        }
    }

    /// Asks where to save the cached file at `path`, and copies it there.
    pub(super) fn ask_save(self: &Rc<Self>, path: &str, name: &str) {
        let dialog = gtk::FileDialog::builder()
            .title(gettext("Download"))
            .initial_name(with_extension(name, path))
            .modal(true)
            .build();
        let (ui, source) = (Rc::downgrade(self), path.to_owned());
        dialog.save(
            Some(&self.window),
            None::<&gio::Cancellable>,
            move |result| {
                let (Some(ui), Ok(file)) = (ui.upgrade(), result) else {
                    return; // Closed, or cancelled.
                };
                let Some(dest) = file.path() else {
                    return ui.toast(&gettext("Couldn't save the file"));
                };
                glib::spawn_future_local(async move {
                    let copied = gio::spawn_blocking(move || std::fs::copy(source, dest)).await;
                    ui.toast(&if matches!(copied, Ok(Ok(_))) {
                        gettext("File saved")
                    } else {
                        gettext("Couldn't save the file")
                    });
                });
            },
        );
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn names_get_the_cached_extension_unless_they_have_one() {
        assert_eq!(with_extension("Foto", "/c/ab12.jpg"), "Foto.jpg");
        assert_eq!(with_extension("informe.pdf", "/c/ab12.pdf"), "informe.pdf");
        assert_eq!(with_extension("Foto", "/c/ab12"), "Foto");
    }
}
