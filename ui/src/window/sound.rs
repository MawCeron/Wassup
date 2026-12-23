//! Sound for stickers: taken from a file or the microphone, cut and encoded.
//!
//! GStreamer runs in its own process, as for voice notes. Any sound becomes a
//! raw file first, mono at 48 kHz, so cutting it and measuring how loud it is
//! need nothing else.

use std::io::{Read, Seek, SeekFrom};
use std::path::{Path, PathBuf};
use std::time::Duration;

use super::*;
use gettextrs::gettext;

const RAW: &str = "audio/x-raw,format=S16LE,rate=48000,channels=1,layout=interleaved";
const BYTES_PER_SECOND: usize = 48_000 * 2;
/// How much sound each measured level covers: 10 ms.
const LEVEL_BYTES: usize = BYTES_PER_SECOND / 100;
/// Longest a conversion may take before it is given up.
const PATIENCE: Duration = Duration::from_secs(60);

/// A sound in a raw file of its own, which goes away with it.
pub(super) struct Sound {
    path: PathBuf,
    pub(super) seconds: f64,
    /// The level of every 10 ms, in dB.
    levels: Vec<f64>,
}

impl Drop for Sound {
    fn drop(&mut self) {
        std::fs::remove_file(&self.path).ok();
    }
}

impl Sound {
    /// The sound of an audio or video file.
    // ponytail: all of it is decoded, 6 MB a minute; seek to the part if long
    // films become a common source.
    pub(super) async fn from_file(source: &Path) -> Result<Self, String> {
        let raw = new_file("raw")?;
        let result = gst(&[
            "filesrc",
            &location(source),
            "!",
            "decodebin",
            "!",
            "audioconvert",
            "!",
            "audioresample",
            "!",
            // Fills with silence what the sound of a video starts late.
            "audiomixer",
            "!",
            RAW,
            "!",
            "filesink",
            &location(&raw),
        ])
        .await;
        let sound = Self::from_raw(raw).await;
        result.and(sound)
    }

    /// Takes over a raw file.
    pub(super) async fn from_raw(path: PathBuf) -> Result<Self, String> {
        let file = path.clone();
        let measured = gio::spawn_blocking(move || measure(&file)).await;
        let (seconds, levels) = measured.ok().and_then(Result::ok).unwrap_or_default();
        let sound = Self {
            path,
            seconds,
            levels,
        };
        if sound.seconds > 0.0 {
            Ok(sound)
        } else {
            Err(gettext("It has no sound"))
        }
    }

    /// Writes a part of it, in seconds, as Ogg Opus, which WhatsApp plays.
    pub(super) async fn encode(&self, from: f64, to: f64) -> Result<PathBuf, String> {
        let (start, end) = (byte_at(from), byte_at(to));
        let part = new_file("raw")?;
        let ogg = new_file("ogg")?;
        let written = copy_part(&self.path, start, end, &part);
        let result = match written {
            Ok(()) => {
                gst(&[
                    "filesrc",
                    &location(&part),
                    "!",
                    "rawaudioparse",
                    "format=pcm",
                    "pcm-format=s16le",
                    "sample-rate=48000",
                    "num-channels=1",
                    "!",
                    "audioconvert",
                    "!",
                    "opusenc",
                    "bitrate=48000",
                    "!",
                    "oggmux",
                    "!",
                    "filesink",
                    &location(&ogg),
                ])
                .await
            }
            Err(e) => Err(e.to_string()),
        };
        std::fs::remove_file(part).ok();
        if result.is_err() {
            std::fs::remove_file(&ogg).ok();
        }
        result.map(|()| ogg)
    }

    /// The waveform of a part of it, in seconds.
    pub(super) fn bars(&self, from: f64, to: f64) -> Vec<u8> {
        bars_from_levels(self.levels_in(from, to))
    }

    /// The same to look at, as loud as it is next to the rest of the sound.
    pub(super) fn bars_in_whole(&self, from: f64, to: f64) -> Vec<u8> {
        bars_against(self.levels_in(from, to), loudest(&self.levels))
    }

    fn levels_in(&self, from: f64, to: f64) -> &[f64] {
        let level = |t: f64| (byte_at(t) / LEVEL_BYTES).min(self.levels.len());
        &self.levels[level(from)..level(to).max(level(from))]
    }
}

/// Starts recording the default microphone to a raw file.
pub(super) fn record() -> Result<(gio::Subprocess, PathBuf), String> {
    let raw = new_file("raw")?;
    let process = spawn(&[
        "autoaudiosrc",
        "!",
        "audioconvert",
        "!",
        "audioresample",
        "!",
        RAW,
        "!",
        "filesink",
        &location(&raw),
    ])?;
    Ok((process, raw))
}

/// The kinds of video that can be copied without their sound.
const VIDEO: &str = "video/x-h264;video/x-h265;video/x-av1;video/x-vp9;video/x-vp8;video/mpeg";

/// Copies a video, as it is, without its sound. `muxer` is the element that
/// writes the copy, with its options.
pub(super) async fn without_sound(video: &Path, muxer: &[&str]) -> Result<PathBuf, String> {
    let copy = new_file("mp4")?;
    let (from, to) = (location(video), location(&copy));
    // It stops before decoding. parsebin would rewrite the video for the decoder
    // installed, and with OpenH264 the copy comes out damaged.
    let stop = format!("caps={VIDEO}");
    let mut pipeline = vec!["filesrc", &from, "!", "decodebin", &stop];
    pipeline.extend(["expose-all-streams=false", "!", VIDEO, "!"]);
    pipeline.extend(muxer);
    pipeline.extend(["!", "filesink", &to]);
    let result = gst(&pipeline).await;
    if result.is_err() {
        std::fs::remove_file(&copy).ok();
    }
    result.map(|()| copy)
}

/// Runs a GStreamer pipeline to its end.
pub(super) async fn gst(pipeline: &[&str]) -> Result<(), String> {
    let process = spawn(pipeline)?;
    let done = glib::future_with_timeout(PATIENCE, process.wait_future()).await;
    if matches!(done, Ok(Ok(()))) && process.is_successful() {
        return Ok(());
    }
    process.force_exit(); // Does nothing if it already ended.
    Err(gettext("The file can't be read"))
}

/// GStreamer in a process that the kernel kills if the window dies, so the
/// microphone never stays open after Wassup.
fn spawn(pipeline: &[&str]) -> Result<gio::Subprocess, String> {
    let args: Vec<&std::ffi::OsStr> = [
        "setpriv",
        "--pdeathsig",
        "KILL",
        "gst-launch-1.0",
        "-q",
        "-e",
    ]
    .iter()
    .chain(pipeline)
    .map(std::ffi::OsStr::new)
    .collect();
    gio::Subprocess::newv(
        &args,
        gio::SubprocessFlags::STDOUT_SILENCE | gio::SubprocessFlags::STDERR_SILENCE,
    )
    .map_err(|e| e.to_string())
}

pub(super) fn location(path: &Path) -> String {
    format!("location={}", path.display())
}

/// The name of a file to work on, where the daemon can read it too.
pub(super) fn new_file(extension: &str) -> Result<PathBuf, String> {
    thread_local!(static COUNT: Cell<u32> = const { Cell::new(0) });
    let n = COUNT.replace(COUNT.get() + 1);
    let dir = outgoing_dir();
    std::fs::DirBuilder::new()
        .recursive(true)
        .mode(0o700)
        .create(&dir)
        .map_err(|e| e.to_string())?;
    Ok(dir.join(format!(
        "sticker-{}-{n}.{extension}",
        glib::monotonic_time()
    )))
}

/// Where a moment is in a raw file, on a whole sample.
fn byte_at(seconds: f64) -> usize {
    (seconds.max(0.0) * 48_000.0).round() as usize * 2
}

fn copy_part(from: &Path, start: usize, end: usize, to: &Path) -> std::io::Result<()> {
    let mut source = std::fs::File::open(from)?;
    source.seek(SeekFrom::Start(start as u64))?;
    let mut part = source.take(end.saturating_sub(start) as u64);
    std::io::copy(&mut part, &mut std::fs::File::create(to)?).map(|_| ())
}

/// The length of a raw file, in seconds, and the level of every 10 ms.
fn measure(raw: &Path) -> std::io::Result<(f64, Vec<f64>)> {
    let mut file = std::fs::File::open(raw)?;
    let seconds = file.metadata()?.len() as f64 / BYTES_PER_SECOND as f64;
    let (mut levels, mut chunk) = (Vec::new(), Vec::new());
    loop {
        chunk.clear();
        if Read::by_ref(&mut file)
            .take(LEVEL_BYTES as u64)
            .read_to_end(&mut chunk)?
            < 2
        {
            return Ok((seconds, levels));
        }
        levels.push(level(&chunk));
    }
}

/// How loud some raw sound is, in dB below the loudest there can be.
fn level(raw: &[u8]) -> f64 {
    let samples = raw.len() / 2;
    let sum: f64 = raw
        .as_chunks::<2>()
        .0
        .iter()
        .map(|s| (f64::from(i16::from_le_bytes(*s)) / 32_768.0).powi(2))
        .sum();
    10.0 * (sum / samples.max(1) as f64).log10()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn levels_and_places_in_a_raw_sound() {
        assert_eq!(level(&[0; 200]), f64::NEG_INFINITY);
        let full: Vec<u8> = i16::MIN.to_le_bytes().repeat(100);
        assert!(level(&full).abs() < 0.01);
        assert_eq!(byte_at(1.0), BYTES_PER_SECOND);
        assert_eq!(byte_at(-1.0), 0);
        assert_eq!(byte_at(0.123_456_7) % 2, 0);
    }
}
