//! Turning images into WhatsApp stickers: 512x512 WebP, still ones under 100 KB
//! and animated ones under 500 KB.

use gettextrs::gettext;
use gtk::gdk_pixbuf::{Colorspace, Pixbuf};
use gtk::{gio, glib, prelude::*};
use libwebp_sys as webp;

/// WhatsApp's sticker size and its limit for static stickers.
pub const SIZE: i32 = 512;
const MAX_BYTES: usize = 100 * 1024;
/// Tried in order until the result fits; photos need the lower ones.
const QUALITIES: [f32; 5] = [80.0, 65.0, 50.0, 35.0, 20.0];

/// WhatsApp's limit for animated stickers.
const MAX_ANIMATED: usize = 500 * 1024;
/// Quality and how many frames to go forward each time, tried in order until
/// the result fits.
const ANIMATED: [(f32, usize); 7] = [
    (75.0, 1),
    (55.0, 1),
    (35.0, 1),
    (35.0, 2),
    (20.0, 2),
    (8.0, 2),
    (1.0, 3),
];
/// Size of an RGBA frame of a sticker.
pub const FRAME_BYTES: usize = (SIZE * SIZE * 4) as usize;

// libwebp-sys links libwebp, which does not include the animation encoder.
#[link(name = "webpmux")]
unsafe extern "C" {}

/// Lossy WebP encoding through the system's libwebp.
fn encode(rgba: &[u8], width: i32, height: i32, stride: i32, quality: f32) -> Option<Vec<u8>> {
    if rgba.len() < (stride * height) as usize {
        return None;
    }
    let mut out = std::ptr::null_mut();
    // SAFETY: rgba holds height rows of stride bytes, checked above; libwebp
    // allocates the output, which is copied and then freed with WebPFree.
    unsafe {
        let len = webp::WebPEncodeRGBA(rgba.as_ptr(), width, height, stride, quality, &mut out);
        if len == 0 || out.is_null() {
            return None;
        }
        let webp = std::slice::from_raw_parts(out, len).to_vec();
        webp::WebPFree(out.cast());
        Some(webp)
    }
}

/// Centres an image on a transparent SIZE x SIZE canvas and encodes it,
/// lowering the quality until it fits WhatsApp's limit.
pub fn from_pixbuf(image: &Pixbuf) -> Result<Vec<u8>, String> {
    let image = image.add_alpha(false, 0, 0, 0).map_err(|e| e.to_string())?;
    let canvas = Pixbuf::new(Colorspace::Rgb, true, 8, SIZE, SIZE).ok_or("out of memory")?;
    canvas.fill(0); // Transparent.
    let (w, h) = (image.width().min(SIZE), image.height().min(SIZE));
    image.copy_area(0, 0, w, h, &canvas, (SIZE - w) / 2, (SIZE - h) / 2);
    let pixels = canvas.read_pixel_bytes();
    QUALITIES
        .iter()
        .filter_map(|&q| encode(&pixels, SIZE, SIZE, canvas.rowstride(), q))
        .find(|webp| webp.len() <= MAX_BYTES)
        .ok_or_else(|| gettext("The image is too detailed to fit in a sticker"))
}

/// Makes an animated sticker from RGBA frames of its size, lowering the quality
/// and then the frames each second until it fits WhatsApp's limit.
pub fn from_frames(frames: &[Vec<u8>], fps: u32) -> Result<Vec<u8>, String> {
    if frames.iter().any(|f| f.len() != FRAME_BYTES) {
        return Err("bad frame".into());
    }
    ANIMATED
        .iter()
        .filter_map(|&(quality, step)| animate(frames, fps, quality, step))
        .find(|webp| webp.len() <= MAX_ANIMATED)
        .ok_or_else(|| gettext("The video is too detailed to fit in a sticker"))
}

/// An animated WebP, that loops, with one of every `step` frames.
fn animate(frames: &[Vec<u8>], fps: u32, quality: f32, step: usize) -> Option<Vec<u8>> {
    let at = |frame: usize| (frame * 1000 / fps as usize) as i32;
    let abi = webp::WebPGetMuxABIVersion();
    let mut config = webp::WebPConfig::new().ok()?;
    config.quality = quality;
    config.thread_level = 1;
    // SAFETY: the options, the picture and the data are plain structs libwebp
    // fills in. Every frame holds SIZE rows of SIZE RGBA pixels, checked by the
    // caller, and is copied into the picture. The encoder, the picture's pixels
    // and the data are freed once, whatever fails in between.
    unsafe {
        let mut options: webp::WebPAnimEncoderOptions = std::mem::zeroed();
        if webp::WebPAnimEncoderOptionsInitInternal(&mut options, abi) == 0 {
            return None;
        }
        let encoder = webp::WebPAnimEncoderNewInternal(SIZE, SIZE, &options, abi);
        if encoder.is_null() {
            return None;
        }
        let added = frames.iter().enumerate().step_by(step).all(|(i, frame)| {
            let Ok(mut picture) = webp::WebPPicture::new() else {
                return false;
            };
            picture.use_argb = 1;
            picture.width = SIZE;
            picture.height = SIZE;
            let ok = webp::WebPPictureImportRGBA(&mut picture, frame.as_ptr(), SIZE * 4) != 0
                && webp::WebPAnimEncoderAdd(encoder, &mut picture, at(i), &config) != 0;
            webp::WebPPictureFree(&mut picture);
            ok
        });
        let mut data: webp::WebPData = std::mem::zeroed();
        // A last call without a picture says when the last frame ends.
        let done = added
            && webp::WebPAnimEncoderAdd(
                encoder,
                std::ptr::null_mut(),
                at(frames.len()),
                std::ptr::null(),
            ) != 0
            && webp::WebPAnimEncoderAssemble(encoder, &mut data) != 0;
        webp::WebPAnimEncoderDelete(encoder);
        let made = (done && !data.bytes.is_null())
            .then(|| std::slice::from_raw_parts(data.bytes, data.size).to_vec());
        webp::WebPFree(data.bytes.cast_mut().cast());
        made
    }
}

/// Reads an image file scaled down to fit a sticker. Decoding runs in
/// glycin's sandboxed loaders.
pub async fn from_file(path: &std::path::Path) -> Result<Vec<u8>, String> {
    let stream = gio::File::for_path(path)
        .read_future(glib::Priority::DEFAULT)
        .await
        .map_err(|e| e.to_string())?;
    let image = Pixbuf::from_stream_at_scale_future(&stream, SIZE, SIZE, true)
        .await
        .map_err(|e| e.to_string())?;
    from_pixbuf(&image)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn makes_an_animation_within_the_limit() {
        let mut seed = 1u32;
        // Noise, the hardest to fit, and a plain color.
        let mut noise = || {
            (0..FRAME_BYTES)
                .map(|i| {
                    seed = seed.wrapping_mul(1_103_515_245).wrapping_add(12_345);
                    if i % 4 == 3 { 255 } else { (seed >> 16) as u8 }
                })
                .collect::<Vec<u8>>()
        };
        let frames = [noise(), vec![200; FRAME_BYTES], noise()];
        let webp = from_frames(&frames, 15).unwrap();
        assert!(webp.len() <= MAX_ANIMATED, "{} bytes", webp.len());
        assert_eq!(&webp[8..16], b"WEBPVP8X");
        assert_ne!(webp[20] & 0x02, 0, "animated");
        assert!(from_frames(&[vec![0; 4]], 15).is_err());
    }

    #[test]
    fn makes_a_square_webp_within_the_limit() {
        // A noisy image is the hard case for size.
        let image = Pixbuf::new(Colorspace::Rgb, false, 8, 300, 200).unwrap();
        let mut seed = 1u32;
        let bytes: Vec<u8> = (0..image.rowstride() * 200)
            .map(|_| {
                seed = seed.wrapping_mul(1_103_515_245).wrapping_add(12_345);
                (seed >> 16) as u8
            })
            .collect();
        let image = Pixbuf::from_bytes(
            &glib::Bytes::from_owned(bytes),
            Colorspace::Rgb,
            false,
            8,
            300,
            200,
            image.rowstride(),
        );
        let webp = from_pixbuf(&image).unwrap();
        assert!(webp.len() <= MAX_BYTES, "{} bytes", webp.len());
        assert_eq!(&webp[0..4], b"RIFF");
        assert_eq!(&webp[8..12], b"WEBP");
    }
}
