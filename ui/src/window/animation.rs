//! Animated stickers, which WhatsApp sends as animated WebP files.
//!
//! The frames are decoded one at a time with libwebp's animation decoder, so
//! a playing sticker costs about two frames of memory (a few megabytes)
//! however long it is, where decoding them all at once would cost one per
//! frame. A sticker plays only while it is wanted: while its row shows it in a
//! conversation, or while the pointer is over it in the picker. Lists keep many
//! more rows than fit on screen, so out of sight it goes back to its still image
//! and frees the decoder.

use std::collections::HashMap;
use std::ffi::c_int;
use std::io::Read;
use std::rc::{Rc, Weak};
use std::time::Duration;

use libwebp_sys as webp;

use super::*;

// libwebp-sys links libwebp, which does not include the animation decoder.
#[link(name = "webpdemux")]
unsafe extern "C" {}

/// Shortest time a frame is shown: browsers do the same with the 0 ms and
/// 10 ms delays some tools write, which would otherwise play too fast.
const MIN_FRAME: Duration = Duration::from_millis(20);
/// How often a sticker that is not on screen checks whether it is back.
const PAUSED_CHECK: Duration = Duration::from_millis(250);

/// Whether the start of a file is a WebP with its animation flag set.
fn is_animated(head: &[u8]) -> bool {
    head.len() > 20
        && &head[..4] == b"RIFF"
        && &head[8..12] == b"WEBP"
        && &head[12..16] == b"VP8X"
        && head[20] & 0x02 != 0
}

/// An animated WebP being played.
struct Animation {
    decoder: *mut webp::WebPAnimDecoder,
    /// The decoder reads from this for as long as it lives.
    _data: Box<[u8]>,
    width: i32,
    height: i32,
    /// End of the last frame, in milliseconds from the start of the loop.
    last_end: c_int,
}

impl Animation {
    /// None if the file is not an animation, or libwebp cannot read it.
    fn open(path: &str) -> Option<Self> {
        let data = std::fs::read(path).ok()?.into_boxed_slice();
        if !is_animated(&data) {
            return None;
        }
        let webp_data = webp::WebPData {
            bytes: data.as_ptr(),
            size: data.len(),
        };
        // SAFETY: the options and the info are plain structs libwebp fills in,
        // and `data`, which the decoder keeps pointing to, is stored with it.
        unsafe {
            let mut options: webp::WebPAnimDecoderOptions = std::mem::zeroed();
            if webp::WebPAnimDecoderOptionsInit(&mut options) == 0 {
                return None;
            }
            options.color_mode = webp::WEBP_CSP_MODE::MODE_RGBA;
            options.use_threads = 0;
            let decoder = webp::WebPAnimDecoderNew(&webp_data, &options);
            if decoder.is_null() {
                return None;
            }
            let mut info: webp::WebPAnimInfo = std::mem::zeroed();
            if webp::WebPAnimDecoderGetInfo(decoder, &mut info) == 0 || info.frame_count < 2 {
                webp::WebPAnimDecoderDelete(decoder);
                return None;
            }
            Some(Self {
                decoder,
                _data: data,
                width: i32::try_from(info.canvas_width).ok()?,
                height: i32::try_from(info.canvas_height).ok()?,
                last_end: 0,
            })
        }
    }

    /// The next frame and how long to show it. After the last frame it
    /// starts over, as the sticker loops.
    fn next_frame(&mut self) -> Option<(gdk::Texture, Duration)> {
        // SAFETY: `decoder` is valid until drop; the buffer GetNext returns
        // holds the whole canvas and stays valid until the next call, and it
        // is copied before then.
        unsafe {
            if webp::WebPAnimDecoderHasMoreFrames(self.decoder) == 0 {
                webp::WebPAnimDecoderReset(self.decoder);
                self.last_end = 0;
            }
            let mut buffer: *mut u8 = std::ptr::null_mut();
            let mut end: c_int = 0;
            if webp::WebPAnimDecoderGetNext(self.decoder, &mut buffer, &mut end) == 0
                || buffer.is_null()
            {
                return None;
            }
            let stride = self.width as usize * 4;
            let pixels = std::slice::from_raw_parts(buffer, stride * self.height as usize);
            let texture = gdk::MemoryTexture::new(
                self.width,
                self.height,
                gdk::MemoryFormat::R8g8b8a8,
                &glib::Bytes::from(pixels),
                stride,
            );
            let shown = Duration::from_millis((end - self.last_end).max(0) as u64);
            self.last_end = end;
            Some((texture.upcast(), shown.max(MIN_FRAME)))
        }
    }
}

impl Drop for Animation {
    fn drop(&mut self) {
        // SAFETY: `decoder` came from WebPAnimDecoderNew and is deleted once.
        unsafe { webp::WebPAnimDecoderDelete(self.decoder) }
    }
}

/// What a picture shows while it plays. It holds no frame, as it can outlive
/// the picture.
#[derive(Default)]
struct Shown {
    /// The image to put back while it is out of sight.
    still: RefCell<Option<gdk::Paintable>>,
    frame: glib::WeakRef<gdk::Texture>,
}

impl Shown {
    /// Whether the picture has a frame of this animation, not another image.
    fn is_frame(&self, image: &gdk::Paintable) -> bool {
        self.frame
            .upgrade()
            .is_some_and(|f| f.upcast_ref::<gdk::Paintable>() == image)
    }

    fn show(&self, picture: &gtk::Picture, frame: &gdk::Texture) {
        // The still image may arrive after the first frames.
        if let Some(image) = picture.paintable().filter(|i| !self.is_frame(i)) {
            self.still.replace(Some(image));
        }
        self.frame.set(Some(frame));
        picture.set_paintable(Some(frame));
    }

    fn hide(&self, picture: &gtk::Picture) {
        let playing = picture.paintable().is_some_and(|i| self.is_frame(&i));
        if let Some(still) = self.still.take().filter(|_| playing) {
            picture.set_paintable(Some(&still));
        }
    }
}

thread_local! {
    /// The animation each picture is playing, to stop the one it replaces.
    static PLAYING: RefCell<HashMap<usize, Rc<Shown>>> = RefCell::default();
}

/// Whether a picture is inside the visible part of the list it is in.
fn in_sight(picture: &gtk::Picture) -> bool {
    if !picture.is_mapped() {
        return false;
    }
    let list = picture.ancestor(gtk::ScrolledWindow::static_type());
    let Some((list, place)) = list.and_then(|l| picture.compute_bounds(&l).map(|b| (l, b))) else {
        return true;
    };
    place.y() < list.height() as f32 && place.y() + place.height() > 0.0
}

/// Plays the sticker in `path` in a picture, if it is animated, for as long
/// as `wanted` says it should: it is asked before every frame. Playing in a
/// picture again stops the earlier playback.
pub(super) fn play(
    picture: &gtk::Picture,
    path: &str,
    wanted: impl Fn(&gtk::Picture) -> bool + 'static,
) {
    let mut head = [0; 21];
    let read = std::fs::File::open(path).and_then(|mut f| f.read_exact(&mut head));
    if read.is_err() || !is_animated(&head) {
        return;
    }
    let shown = Rc::new(Shown::default());
    PLAYING.with(|p| {
        let before = p
            .borrow_mut()
            .insert(picture.as_ptr() as usize, shown.clone());
        // Starting over: what it shows now is a frame, not the still image.
        if let (Some(before), Some(image)) = (before, picture.paintable())
            && before.is_frame(&image)
        {
            shown.still.replace(before.still.take());
            shown.frame.set(before.frame.upgrade().as_ref());
        }
    });
    tick(
        path.to_owned(),
        None,
        Rc::downgrade(&shown),
        picture.downgrade(),
        Rc::new(wanted),
    );
}

fn tick(
    path: String,
    mut animation: Option<Animation>,
    shown: Weak<Shown>,
    picture: glib::WeakRef<gtk::Picture>,
    wanted: Rc<dyn Fn(&gtk::Picture) -> bool>,
) {
    let Some(now) = shown.upgrade() else { return };
    let Some(widget) = picture.upgrade().filter(|w| wanted(w)) else {
        now.still.take();
        return;
    };
    let delay = if in_sight(&widget) {
        let playing = animation.take().or_else(|| Animation::open(&path));
        let Some((playing, (frame, length))) =
            playing.and_then(|mut a| a.next_frame().map(|f| (a, f)))
        else {
            return;
        };
        now.show(&widget, &frame);
        animation = Some(playing);
        length
    } else {
        if animation.take().is_some() {
            now.hide(&widget);
            crate::memory::give_back();
        }
        PAUSED_CHECK
    };
    glib::timeout_add_local_once(delay, move || tick(path, animation, shown, picture, wanted));
}

#[cfg(test)]
mod tests {
    use super::is_animated;

    fn webp(chunk: &[u8; 4], flags: u8) -> Vec<u8> {
        let mut head = b"RIFF\0\0\0\0WEBP".to_vec();
        head.extend_from_slice(chunk);
        head.extend_from_slice(&[10, 0, 0, 0, flags, 0, 0, 0, 0, 0]);
        head
    }

    #[test]
    fn only_a_webp_with_the_animation_flag_is_animated() {
        assert!(is_animated(&webp(b"VP8X", 0x12)));
        assert!(!is_animated(&webp(b"VP8X", 0x10)), "a still sticker");
        assert!(!is_animated(&webp(b"VP8 ", 0x12)), "a plain lossy WebP");
        assert!(!is_animated(b"RIFF"), "a truncated file");
        assert!(
            !is_animated(&[0x89, b'P', b'N', b'G'].repeat(6)),
            "another format"
        );
    }
}
