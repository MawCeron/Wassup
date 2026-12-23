//! Giving memory back to the system.

use std::cell::Cell;
use std::ffi::c_int;
use std::time::Duration;

use gtk::{gio, glib};

unsafe extern "C" {
    /// glibc's. It returns the free memory that the allocator keeps.
    fn malloc_trim(pad: usize) -> c_int;
}

/// How long to wait, as what was closed is still being freed.
const WAIT: Duration = Duration::from_secs(2);

thread_local! {
    static WAITING: Cell<bool> = const { Cell::new(false) };
}

/// Returns the memory of something large that was just closed. Freeing it is not
/// enough: the frames of videos and stickers are blocks that glibc keeps to
/// reuse, over 200 MB after a chat full of animated stickers.
pub fn give_back() {
    if WAITING.replace(true) {
        return;
    }
    glib::timeout_add_local_once(WAIT, || {
        WAITING.set(false);
        // SAFETY: it can be called at any time, from any thread.
        gio::spawn_blocking(|| unsafe { malloc_trim(0) });
    });
}
