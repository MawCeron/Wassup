//! A frame of a video, which goes with it as its thumbnail.
//!
//! The daemon cannot decode video, and GTK can, so the UI makes the image.

use std::time::Duration;

use super::*;

/// Longest side of the frame, in pixels: it is a small preview.
const FRAME_SIDE: f64 = 320.0;
/// How long a video may take to show its first frame.
const FRAME_WAIT: Duration = Duration::from_secs(4);
/// After a video is ready, how long to give its first frame before taking it.
const FRAME_SETTLE: Duration = Duration::from_millis(300);

impl Window {
    /// Writes the first frame of the video at `path` as a PNG in the folder
    /// the daemon reads from, and returns its path; `None` if GTK cannot
    /// decode the video or does not show a frame in time.
    pub(super) async fn video_frame(&self, path: &str) -> Option<String> {
        let texture = self.video_texture(path, FRAME_SIDE).await?;
        let dir = outgoing_dir();
        let file = dir.join(format!("frame-{}.png", glib::monotonic_time()));
        std::fs::DirBuilder::new()
            .recursive(true)
            .mode(0o700)
            .create(&dir)
            .ok()?;
        texture.save_to_png(&file).ok()?;
        Some(file.to_string_lossy().into_owned())
    }

    /// The first frame of the video at `path`, no larger than `side` pixels
    /// on its longest side; `None` if GTK cannot decode the video or does not
    /// show a frame in time.
    pub(super) async fn video_texture(&self, path: &str, side: f64) -> Option<gdk::Texture> {
        let media = gtk::MediaFile::for_filename(path);
        let (ready, wait) = async_channel::bounded::<()>(1);
        media.connect_invalidate_contents({
            let ready = ready.clone();
            move |media| {
                if media.is_prepared() {
                    ready.try_send(()).ok();
                }
            }
        });
        media.connect_prepared_notify({
            let ready = ready.clone();
            move |media| {
                if media.is_prepared() {
                    let ready = ready.clone();
                    glib::timeout_add_local_once(FRAME_SETTLE, move || {
                        ready.try_send(()).ok();
                    });
                }
            }
        });
        media.connect_error_notify(move |_| {
            ready.try_send(()).ok();
        });
        glib::future_with_timeout(FRAME_WAIT, wait.recv())
            .await
            .ok()?
            .ok()?;
        let texture = self.render_frame(&media, side);
        media.clear();
        texture
    }

    fn render_frame(&self, media: &gtk::MediaFile, side: f64) -> Option<gdk::Texture> {
        if media.error().is_some() || !media.is_prepared() {
            return None;
        }
        let (width, height) = (media.intrinsic_width(), media.intrinsic_height());
        if width <= 0 || height <= 0 {
            return None;
        }
        let k = (side / f64::from(width.max(height))).min(1.0);
        let (width, height) = (
            (f64::from(width) * k).round().max(1.0),
            (f64::from(height) * k).round().max(1.0),
        );
        let snapshot = gtk::Snapshot::new();
        media.current_image().snapshot(&snapshot, width, height);
        let node = snapshot.to_node()?;
        let renderer = self.window.native()?.renderer()?;
        Some(renderer.render_texture(
            &node,
            Some(&gtk::graphene::Rect::new(
                0.0,
                0.0,
                width as f32,
                height as f32,
            )),
        ))
    }
}
