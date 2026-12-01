//! GIFs: the videos WhatsApp shows as short, silent, looping animations.
//!
//! A GIF is an MP4 file, played through GTK's media support, which uses
//! GStreamer. A playing one holds a pipeline, so it plays only while its row
//! shows it on screen, and lets go of it as soon as it does not.

use std::cell::Cell;
use std::collections::HashMap;
use std::rc::{Rc, Weak};
use std::time::Duration;

use super::*;

/// How often a playing GIF checks that its row still wants it.
const CHECK: Duration = Duration::from_millis(500);

/// How many times a GIF in a message plays before it rests.
const PLAYS: u32 = 2;

thread_local! {
    /// The GIF each picture is playing, to stop the one it replaces.
    static PLAYING: RefCell<HashMap<usize, Rc<()>>> = RefCell::default();
    /// What starts again the GIF of each picture that shows one in a message.
    static REPLAY: RefCell<HashMap<usize, Rc<dyn Fn()>>> = RefCell::default();
}

/// Plays the GIF in `path` in a picture for as long as `wanted` says it should.
/// Until its first frame is ready the picture keeps what it shows, the
/// thumbnail. Playing in a picture again stops the earlier playback.
pub(super) fn play(
    picture: &gtk::Picture,
    path: &str,
    wanted: impl Fn(&gtk::Picture) -> bool + 'static,
) {
    let token = Rc::new(());
    PLAYING.with(|p| {
        p.borrow_mut()
            .insert(picture.as_ptr() as usize, token.clone())
    });
    let media = gtk::MediaFile::for_filename(path);
    media.set_loop(true);
    media.set_muted(true);
    media.connect_prepared_notify(glib::clone!(
        #[weak]
        picture,
        move |media| {
            if media.is_prepared() {
                picture.set_paintable(Some(media));
                media.play();
            }
        }
    ));
    let token = Rc::downgrade(&token);
    let picture = picture.downgrade();
    glib::timeout_add_local(CHECK, move || check(&media, &token, &picture, &wanted));
}

/// Keeps a GIF playing while it is wanted and visible, and ends it otherwise.
fn check(
    media: &gtk::MediaFile,
    token: &Weak<()>,
    picture: &glib::WeakRef<gtk::Picture>,
    wanted: &impl Fn(&gtk::Picture) -> bool,
) -> glib::ControlFlow {
    let picture = picture
        .upgrade()
        .filter(|p| token.upgrade().is_some() && wanted(p));
    let Some(picture) = picture else {
        media.pause();
        media.clear();
        return glib::ControlFlow::Break;
    };
    if media.is_prepared() {
        // Now and then GTK's loop does not wrap: the clip stays on its last
        // frame while it still says it is playing, and never ends.
        if media.is_playing() && media.duration() > 0 && media.timestamp() >= media.duration() {
            media.seek(0);
        }
        if picture.is_mapped() && !media.is_playing() {
            media.play();
        } else if !picture.is_mapped() && media.is_playing() {
            media.pause();
        }
    }
    glib::ControlFlow::Continue
}

/// Plays the GIF in `path` in a message's picture twice, then rests on its
/// first frame with `badge` over it. `replay` plays it twice again.
pub(super) fn play_twice(
    picture: &gtk::Picture,
    badge: &gtk::Label,
    path: &str,
    wanted: impl Fn(&gtk::Picture) -> bool + Clone + 'static,
) {
    badge.set_visible(false);
    let key = picture.as_ptr() as usize;
    REPLAY.with(|r| {
        let (picture, badge, path, wanted) = (
            picture.downgrade(),
            badge.downgrade(),
            path.to_owned(),
            wanted.clone(),
        );
        r.borrow_mut().insert(
            key,
            Rc::new(move || {
                if let (Some(picture), Some(badge)) = (picture.upgrade(), badge.upgrade()) {
                    play_twice(&picture, &badge, &path, wanted.clone());
                }
            }),
        );
    });
    let token = Rc::new(());
    PLAYING.with(|p| p.borrow_mut().insert(key, token.clone()));
    let media = gtk::MediaFile::for_filename(path);
    media.set_muted(true);
    let rounds = Rc::new(Cell::new(0));
    let rested = Rc::new(Cell::new(false));
    media.connect_prepared_notify(glib::clone!(
        #[weak]
        picture,
        move |media| {
            if media.is_prepared() {
                picture.set_paintable(Some(media));
                media.play();
            }
        }
    ));
    media.connect_ended_notify(glib::clone!(
        #[weak]
        picture,
        #[weak]
        badge,
        #[strong]
        rounds,
        #[strong]
        rested,
        move |media| {
            if media.is_ended() && !rested.get() {
                end_round(media, &picture, &badge, &rounds, &rested);
            }
        }
    ));
    let token = Rc::downgrade(&token);
    let (picture, badge) = (picture.downgrade(), badge.downgrade());
    glib::timeout_add_local(CHECK, move || {
        if rested.get() {
            return glib::ControlFlow::Break;
        }
        let picture = picture
            .upgrade()
            .filter(|p| token.upgrade().is_some() && wanted(p));
        let (Some(picture), Some(badge)) = (picture, badge.upgrade()) else {
            media.pause();
            media.clear();
            return glib::ControlFlow::Break;
        };
        if media.is_prepared() {
            // Now and then the end is not announced: the clip stays on its
            // last frame while it still says it is playing.
            if media.is_playing() && media.duration() > 0 && media.timestamp() >= media.duration() {
                end_round(&media, &picture, &badge, &rounds, &rested);
            } else if picture.is_mapped() && !media.is_playing() && !media.is_ended() {
                media.play();
            } else if !picture.is_mapped() && media.is_playing() {
                media.pause();
            }
        }
        glib::ControlFlow::Continue
    });
}

/// Starts the GIF of a message's picture again, if it has one to start.
pub(super) fn replay(picture: &gtk::Picture) {
    if let Some(start) = REPLAY.with(|r| r.borrow().get(&(picture.as_ptr() as usize)).cloned()) {
        start();
    }
}

/// A play ended: plays again, or after the last one rests on the first frame.
fn end_round(
    media: &gtk::MediaFile,
    picture: &gtk::Picture,
    badge: &gtk::Label,
    rounds: &Cell<u32>,
    rested: &Rc<Cell<bool>>,
) {
    rounds.set(rounds.get() + 1);
    media.seek(0);
    if rounds.get() < PLAYS {
        media.play();
        return;
    }
    rested.set(true);
    media.pause();
    badge.set_visible(true);
    // Once the first frame is back, keep it as a still and let go of the
    // stream, which holds a pipeline.
    let (picture, taken) = (picture.downgrade(), Rc::new(Cell::new(false)));
    media.connect_timestamp_notify(move |media| {
        if taken.get() || media.timestamp() * 2 > media.duration() {
            return;
        }
        taken.set(true);
        let (picture, media) = (picture.clone(), media.clone());
        glib::idle_add_local_once(move || {
            if let Some(picture) = picture.upgrade() {
                picture.set_paintable(Some(&media.current_image()));
            }
            media.clear();
        });
    });
}
