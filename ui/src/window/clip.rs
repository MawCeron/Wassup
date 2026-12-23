//! Making a sticker with movement, and sound, from a part of a video.

use std::io::Read;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::time::Duration;

use super::editor::{Canvas, FILL, Tool};
use super::*;
use crate::sticker::{FRAME_BYTES, SIZE};
use gettextrs::gettext;

/// Longest part of a video that a sticker shows, in seconds.
const LONGEST: f64 = 5.0;
/// Frames of the sticker each second.
const FPS: u32 = 15;
/// The kinds of video that are copied without their sound to look at them.
const VIDEO: &str = "video/x-h264;video/x-h265;video/x-av1;video/x-vp9;video/x-vp8;video/mpeg";
/// How long a video may take to open.
const OPEN_WAIT: Duration = Duration::from_secs(10);
/// How often the preview checks whether the part is over.
const CHECK: Duration = Duration::from_millis(40);

impl Window {
    /// Opens a video to make a sticker from: the part is chosen, with its sound
    /// or another, and Send makes the sticker and sends it.
    pub(super) fn sticker_from_video(self: &Rc<Self>, path: PathBuf) {
        let ui = Rc::downgrade(self);
        glib::spawn_future_local(async move {
            let preview = preview_of(&path).await;
            let Some(ui) = ui.upgrade() else { return };
            match preview {
                Some(preview) => ui.choose_clip(&path, preview),
                None => ui.toast(&gettext("Couldn't open the video")),
            }
        });
    }

    fn choose_clip(self: &Rc<Self>, path: &Path, preview: Preview) {
        let media = preview.media.clone();
        let total = media.duration() as f64 / 1e6;
        let size = (media.intrinsic_width(), media.intrinsic_height());
        if size.0 < 1 || size.1 < 1 {
            return self.toast(&gettext("Couldn't open the video"));
        }
        // The sticker is a square of the video, which can be moved and resized.
        let canvas = Canvas::new(media.clone());
        canvas.set_crop_square(true);
        canvas.set_tool(Tool::Crop);
        media.connect_invalidate_contents(glib::clone!(
            #[weak]
            canvas,
            move |_| canvas.queue_draw()
        ));
        let trim = Trim::new();
        trim.reset(total, LONGEST, Vec::new());
        let length = gtk::Label::builder()
            .css_classes(["numeric"])
            .width_chars(6)
            .label(seconds_text(trim.part()))
            .build();
        let cut = gtk::Box::builder()
            .spacing(8)
            .margin_top(12)
            .margin_start(12)
            .margin_end(12)
            .build();
        cut.append(&trim.area);
        cut.append(&length);
        let sound = SoundBar::new(total.min(LONGEST));
        let send = gtk::Button::builder()
            .icon_name("wassup-send-symbolic")
            .tooltip_text(gettext("Send"))
            .build();
        sound.hold(&send);
        let working = adw::Spinner::builder().visible(false).build();
        let header = adw::HeaderBar::new();
        header.pack_end(&send);
        header.pack_end(&working);
        let bottom = gtk::Box::new(gtk::Orientation::Vertical, 0);
        bottom.append(&cut);
        bottom.append(&sound.stack);
        let view = adw::ToolbarView::new();
        view.add_top_bar(&header);
        view.set_content(Some(&canvas));
        view.add_bottom_bar(&bottom);
        let dialog = adw::Dialog::builder()
            .title(gettext("Create a Sticker"))
            .content_width(FILL)
            .content_height(FILL)
            .child(&view)
            .build();

        trim.connect_changed(glib::clone!(
            #[weak]
            trim,
            #[weak]
            sound,
            #[weak]
            media,
            #[weak]
            length,
            move || {
                let part = trim.part();
                length.set_label(&seconds_text(part));
                sound.video_cut(part.1 - part.0);
                if !media.is_seeking() {
                    media.seek((part.0 * 1e6) as i64);
                }
            }
        ));
        // The part plays over and over until the dialog closes.
        let closed = Arc::new(AtomicBool::new(false));
        media.play();
        glib::timeout_add_local(
            CHECK,
            glib::clone!(
                #[strong]
                trim,
                #[strong]
                closed,
                move || {
                    let media = &preview.media;
                    if closed.load(Ordering::Relaxed) {
                        return glib::ControlFlow::Break;
                    }
                    let (from, to) = trim.part();
                    let at = media.timestamp() as f64 / 1e6;
                    if !media.is_seeking() && (at >= to || at < from - 0.5 || !media.is_playing()) {
                        media.seek((from * 1e6) as i64);
                        media.play();
                    }
                    trim.set_playing(Some(at.clamp(from, to)));
                    glib::ControlFlow::Continue
                }
            ),
        );
        // Listening to the video's sound starts its picture over too.
        let restart = glib::clone!(
            #[weak]
            trim,
            #[weak]
            media,
            move || media.seek((trim.part().0 * 1e6) as i64)
        );
        glib::spawn_future_local(glib::clone!(
            #[strong]
            sound,
            #[strong]
            trim,
            #[to_owned]
            path,
            async move { sound.offer_video(&path, trim, restart).await }
        ));
        dialog.connect_closed(glib::clone!(
            #[strong]
            sound,
            #[strong]
            closed,
            move |_| {
                closed.store(true, Ordering::Relaxed);
                sound.stop();
            }
        ));
        send.connect_clicked(glib::clone!(
            #[weak(rename_to = ui)]
            self,
            #[weak]
            dialog,
            #[weak]
            bottom,
            #[weak]
            canvas,
            #[strong]
            sound,
            #[strong]
            trim,
            #[to_owned]
            path,
            move |send| {
                sound.stop();
                let crop = canvas.crop();
                let square = Square::new(size, (crop.x, crop.y), crop.w);
                let (sound, path, closed) = (sound.clone(), path.clone(), closed.clone());
                let (send, working, part) = (send.clone(), working.clone(), trim.part());
                let busy = move |busy: bool| {
                    send.set_visible(!busy);
                    working.set_visible(busy);
                    bottom.set_sensitive(!busy);
                    canvas.set_sensitive(!busy);
                };
                busy(true);
                glib::spawn_future_local(async move {
                    let encoded = sound.encoded().await;
                    let gone = closed.clone();
                    let webp = gio::spawn_blocking(move || {
                        let frames = frames(&path, &square, part, &gone)?;
                        crate::sticker::from_frames(&frames, FPS)
                    })
                    .await;
                    let webp = webp.unwrap_or_else(|_| Err(gettext("The file can't be read")));
                    busy(false);
                    let problem = match (encoded, webp) {
                        (Ok(sound), Ok(webp)) if !closed.load(Ordering::Relaxed) => {
                            dialog.close();
                            return ui.send_new_sticker(&webp, sound);
                        }
                        (Ok(made), webp) => {
                            if let Some((file, _)) = made {
                                std::fs::remove_file(file).ok();
                            }
                            webp.err()
                        }
                        (Err(e), _) => Some(e),
                    };
                    if let Some(problem) = problem.filter(|_| !closed.load(Ordering::Relaxed)) {
                        sound.show_problem(&problem);
                    }
                });
            }
        ));
        dialog.present(Some(&self.window));
    }
}

/// A video to look at while its part is chosen, which goes away with it.
struct Preview {
    media: gtk::MediaFile,
    /// The copy without sound it plays, if the video has sound.
    copy: Option<PathBuf>,
}

impl Drop for Preview {
    fn drop(&mut self) {
        self.media.pause();
        self.media.clear();
        if let Some(copy) = &self.copy {
            std::fs::remove_file(copy).ok();
        }
    }
}

/// Opens a video to look at. Muting it is not an option: the sound server
/// remembers that for the whole application, which would stay silent. So one
/// with sound is copied without it, as it is, which takes a moment.
async fn preview_of(path: &Path) -> Option<Preview> {
    let media = opened(path).await?;
    if !media.has_audio() {
        return Some(Preview { media, copy: None });
    }
    media.clear();
    for muxer in ["mp4mux", "matroskamux"] {
        let copy = new_file("video").ok()?;
        let copied = gst(&[
            "filesrc",
            &location(path),
            "!",
            "parsebin",
            "!",
            VIDEO,
            "!",
            muxer,
            "!",
            "filesink",
            &location(&copy),
        ])
        .await;
        if copied.is_ok()
            && let Some(media) = opened(&copy).await
        {
            let copy = Some(copy);
            return Some(Preview { media, copy });
        }
        std::fs::remove_file(copy).ok();
    }
    None
}

/// A video once it is ready to play; none if GTK can't play it.
async fn opened(path: &Path) -> Option<gtk::MediaFile> {
    let media = gtk::MediaFile::for_filename(path);
    let (ready, wait) = async_channel::bounded::<()>(1);
    media.connect_error_notify({
        let ready = ready.clone();
        move |_| {
            ready.try_send(()).ok();
        }
    });
    media.connect_prepared_notify(move |_| {
        ready.try_send(()).ok();
    });
    glib::future_with_timeout(OPEN_WAIT, wait.recv())
        .await
        .ok()?
        .ok()?;
    let plays = media.is_prepared() && media.has_video() && media.duration() > 0;
    plays.then_some(media)
}

/// A square of a video, in pixels.
#[derive(Debug, PartialEq)]
struct Square {
    /// The size of the whole video.
    size: (i32, i32),
    x: i32,
    y: i32,
    side: i32,
}

impl Square {
    fn new(size: (i32, i32), at: (f32, f32), side: f32) -> Self {
        let side = (side.round() as i32).clamp(1, size.0.min(size.1));
        Self {
            size,
            x: (at.0.round() as i32).clamp(0, size.0 - side),
            y: (at.1.round() as i32).clamp(0, size.1 - side),
            side,
        }
    }

    /// How much to cut from each edge.
    fn cuts(&self) -> [String; 4] {
        [
            format!("left={}", self.x),
            format!("top={}", self.y),
            format!("right={}", self.size.0 - self.x - self.side),
            format!("bottom={}", self.size.1 - self.y - self.side),
        ]
    }
}

/// The frames of a part of a video, in seconds, as RGBA squares of a sticker's
/// size. Gives up when `stop` is set.
// ponytail: gst-launch can't seek, so it decodes what comes before the part and
// drops it; use the GStreamer crate if long videos turn out slow.
fn frames(
    path: &Path,
    square: &Square,
    part: (f64, f64),
    stop: &AtomicBool,
) -> Result<Vec<Vec<u8>>, String> {
    let failed = || gettext("The file can't be read");
    let mut process = Command::new("setpriv")
        .args(["--pdeathsig", "KILL", "gst-launch-1.0", "-q", "filesrc"])
        .arg(location(path))
        .args(["!", "decodebin", "!", "videorate", "!"])
        .arg(format!("video/x-raw,framerate={FPS}/1"))
        // Phones record sideways and note how to turn the picture.
        .args(["!", "videoflip", "video-direction=auto"])
        // The size the square was chosen on, which some videos note apart.
        .args(["!", "videoconvert", "!", "videoscale", "!"])
        .arg(format!(
            "video/x-raw,width={},height={},pixel-aspect-ratio=1/1",
            square.size.0, square.size.1
        ))
        .args(["!", "videocrop"])
        .args(square.cuts())
        .args(["!", "videoconvert", "!"])
        .args(["videoscale", "add-borders=false", "!"])
        .arg(format!(
            "video/x-raw,format=RGBA,width={SIZE},height={SIZE},pixel-aspect-ratio=1/1"
        ))
        .args(["!", "fdsink", "fd=1"])
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::null())
        .spawn()
        .map_err(|e| e.to_string())?;
    let mut out = process.stdout.take().ok_or_else(failed)?;
    let (skip, count) = frames_of(part);
    let mut frames = Vec::with_capacity(count);
    let mut frame = vec![0; FRAME_BYTES];
    let mut n = 0;
    while frames.len() < count && !stop.load(Ordering::Relaxed) {
        if out.read_exact(&mut frame).is_err() {
            break;
        }
        if n >= skip {
            frames.push(frame.clone());
        }
        n += 1;
    }
    process.kill().ok();
    process.wait().ok();
    if frames.is_empty() {
        return Err(failed());
    }
    Ok(frames)
}

/// How many frames come before a part, and how many it has.
fn frames_of((from, to): (f64, f64)) -> (usize, usize) {
    let at = |seconds: f64| (seconds * f64::from(FPS)).round() as usize;
    (at(from), at(to).saturating_sub(at(from)).max(1))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_square_stays_inside_the_video() {
        let square = Square::new((1920, 1080), (420.4, 0.2), 1080.3);
        assert_eq!(
            square.cuts(),
            ["left=420", "top=0", "right=420", "bottom=0"]
        );
        let corner = Square::new((640, 360), (600.0, -4.0), 100.0);
        assert_eq!((corner.x, corner.y, corner.side), (540, 0, 100));
    }

    #[test]
    fn a_part_is_a_run_of_frames() {
        assert_eq!(frames_of((0.0, 5.0)), (0, 75));
        assert_eq!(frames_of((2.0, 2.5)), (30, 8));
        assert_eq!(frames_of((1.0, 1.0)), (15, 1));
    }
}
