//! The waveform of a voice note: its loudness along its length, drawn as
//! bars that take the accent color as the note plays.

use std::collections::HashMap;

use super::*;

/// What a waveform shows: how loud each moment is, and how far playback got.
struct Wave {
    bars: RefCell<Vec<u8>>,
    played: Cell<f64>,
}

thread_local! {
    /// The state of each waveform, by the drawing area's address.
    static WAVES: RefCell<HashMap<usize, Rc<Wave>>> = RefCell::default();
}

/// Space kept at each end for the playhead, in pixels, which is a circle this
/// wide in diameter.
const HEAD: f64 = 10.0;
/// Thickness of a bar, in pixels; the quietest ones are dots of this size.
const BAR: f64 = 2.0;

/// An empty waveform; `set_waveform` gives it values.
pub(super) fn new_waveform() -> gtk::DrawingArea {
    let state = Rc::new(Wave {
        bars: RefCell::default(),
        played: Cell::new(0.0),
    });
    let area = gtk::DrawingArea::builder()
        .hexpand(true)
        .content_height(28)
        .valign(gtk::Align::Center)
        .build();
    WAVES.with(|w| w.borrow_mut().insert(area.as_ptr() as usize, state.clone()));
    area.set_draw_func(move |area, cr, width, height| {
        let bars = state.bars.borrow();
        if bars.is_empty() {
            return;
        }
        let (width, height) = (f64::from(width), f64::from(height));
        // Room is kept at both ends for the playhead.
        let (left, span) = (HEAD / 2.0, width - HEAD);
        let step = span / bars.len() as f64;
        let fraction = state.played.get();
        let style = adw::StyleManager::default();
        let accent = style.accent_color().to_standalone_rgba(style.is_dark());
        let base = area.color();
        cr.set_line_width(BAR);
        cr.set_line_cap(gtk::cairo::LineCap::Round);
        let paint = |color: &gdk::RGBA, alpha: f64| {
            cr.set_source_rgba(
                f64::from(color.red()),
                f64::from(color.green()),
                f64::from(color.blue()),
                f64::from(color.alpha()) * alpha,
            );
        };
        for (i, &value) in bars.iter().enumerate() {
            let x = left + (i as f64 + 0.5) * step;
            let bar = (height * f64::from(value.min(100)) / 100.0).max(BAR);
            let half = ((bar - BAR) / 2.0).max(0.0);
            if x - left < fraction * span {
                paint(&accent, 1.0);
            } else {
                paint(&base, 0.5);
            }
            cr.move_to(x, height / 2.0 - half);
            cr.line_to(x, height / 2.0 + half);
            cr.stroke().ok();
        }
        paint(&accent, 1.0);
        cr.arc(
            left + fraction * span,
            height / 2.0,
            HEAD / 2.0,
            0.0,
            std::f64::consts::TAU,
        );
        cr.fill().ok();
    });
    area
}

/// How far along a waveform of this width a press at `x` is, from 0 to 1,
/// leaving out the room kept at each end for the playhead.
pub(super) fn position_at(width: i32, x: f64) -> f64 {
    ((x - HEAD / 2.0) / (f64::from(width) - HEAD).max(1.0)).clamp(0.0, 1.0)
}

/// Gives a waveform its values, and starts it unplayed.
pub(super) fn set_waveform(area: &gtk::DrawingArea, bars: &[u8]) {
    if let Some(state) = WAVES.with(|w| w.borrow().get(&(area.as_ptr() as usize)).cloned()) {
        state.bars.replace(bars.to_vec());
        state.played.set(0.0);
        area.queue_draw();
    }
}

/// Colors the part of a waveform that has played, from 0 to 1.
pub(super) fn set_played(area: &gtk::DrawingArea, fraction: f64) {
    if let Some(state) = WAVES.with(|w| w.borrow().get(&(area.as_ptr() as usize)).cloned()) {
        let fraction = fraction.clamp(0.0, 1.0);
        if (state.played.get() - fraction).abs() > f64::EPSILON {
            state.played.set(fraction);
            area.queue_draw();
        }
    }
}
