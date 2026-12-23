//! The waveform of a voice note: its loudness along its length, drawn as
//! bars that take the accent color as the note plays.

use std::collections::HashMap;

use super::*;

/// What a waveform shows: how loud each moment is, and how far playback got.
struct Wave {
    bars: RefCell<Vec<u8>>,
    played: Cell<f64>,
    /// How many bars fit across; a waveform with fewer fills from the left,
    /// as a recording does while it grows. 0 spreads the bars over the width.
    slots: Cell<usize>,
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
        slots: Cell::new(0),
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
        let live = state.slots.get() > 0;
        let (width, height) = (f64::from(width), f64::from(height));
        // A playing note keeps room at both ends for its playhead.
        let (left, span) = if live {
            (0.0, width)
        } else {
            (HEAD / 2.0, width - HEAD)
        };
        let step = span / state.slots.get().max(bars.len()) as f64;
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
            if live || x - left < fraction * span {
                paint(&accent, 1.0);
            } else {
                paint(&base, 0.5);
            }
            cr.move_to(x, height / 2.0 - half);
            cr.line_to(x, height / 2.0 + half);
            cr.stroke().ok();
        }
        if !live {
            paint(&accent, 1.0);
            cr.arc(
                left + fraction * span,
                height / 2.0,
                HEAD / 2.0,
                0.0,
                std::f64::consts::TAU,
            );
            cr.fill().ok();
        }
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

/// Shows the last `slots` values of a recording as it goes: all colored, and
/// filling from the left until they fill the width.
pub(super) fn set_live_waveform(area: &gtk::DrawingArea, bars: &[u8], slots: usize) {
    if let Some(state) = WAVES.with(|w| w.borrow().get(&(area.as_ptr() as usize)).cloned()) {
        let from = bars.len().saturating_sub(slots);
        state.bars.replace(bars[from..].to_vec());
        state.played.set(1.0);
        state.slots.set(slots);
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

/// How many values a waveform has, as the phone makes it.
const BARS: usize = 64;

/// The loudness, in dB, of each measurement in what `gst-launch -m` printed:
/// the first value of each `rms=(GValueArray)< ... >`.
pub(super) fn levels_in(output: &str) -> Vec<f64> {
    output
        .lines()
        .filter_map(|line| {
            let at = line.find("rms=(GValueArray)<")? + "rms=(GValueArray)<".len();
            let value = line[at..].split(['>', ',']).next()?.trim();
            value.parse::<f64>().ok()
        })
        .collect()
}

/// Boils the levels down to `BARS` values from 0 to 100, the loudest bar
/// being 100, as the phone scales its own. Empty for silence or no levels.
pub(super) fn bars_from_levels(db: &[f64]) -> Vec<u8> {
    bars_against(db, loudest(db))
}

/// The loudest of some levels, in dB.
pub(super) fn loudest(db: &[f64]) -> f64 {
    db.iter().copied().fold(f64::NEG_INFINITY, f64::max)
}

/// The same, with 100 for this level instead of the loudest bar, so that a
/// quiet part of a sound looks quiet.
pub(super) fn bars_against(db: &[f64], loudest: f64) -> Vec<u8> {
    if db.is_empty() {
        return Vec::new();
    }
    let amplitude = |db: f64| 10f64.powf(db / 20.0);
    let bars: Vec<f64> = (0..BARS)
        .map(|i| {
            let from = i * db.len() / BARS;
            let to = ((i + 1) * db.len() / BARS).max(from + 1).min(db.len());
            db[from.min(db.len() - 1)..to]
                .iter()
                .map(|&v| amplitude(v))
                .fold(0.0, f64::max)
        })
        .collect();
    let loudest = amplitude(loudest);
    if loudest <= 0.0 {
        return Vec::new();
    }
    // A square-root-like curve keeps quiet speech visible next to loud.
    bars.iter()
        .map(|&a| ((a / loudest).powf(0.6) * 100.0).round() as u8)
        .collect()
}

/// Quietest and loudest levels, in dB, a recording's live bars span.
const LIVE_FLOOR: f64 = -60.0;
const LIVE_CEILING: f64 = -5.0;

/// One live bar, from 0 to 100, for a level in dB. The waveform sent at the end
/// is scaled to the whole note instead, which is not known while it goes.
pub(super) fn live_bar(db: f64) -> u8 {
    (((db - LIVE_FLOOR) / (LIVE_CEILING - LIVE_FLOOR)).clamp(0.0, 1.0) * 100.0).round() as u8
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn levels_are_read_from_the_messages() {
        let output = "Setting pipeline to PAUSED ...\n\
            Got message #63 from element \"level0\" (element): level, endtime=(guint64)20000000, rms=(GValueArray)< -20.5 >, peak=(GValueArray)< -10 >;\n\
            Got message #64 from element \"level0\" (element): level, endtime=(guint64)40000000, rms=(GValueArray)< -inf >, peak=(GValueArray)< -inf >;\n\
            Got EOS from element";
        let levels = levels_in(output);
        assert_eq!(levels.len(), 2);
        assert_eq!(levels[0], -20.5);
        assert!(levels[1].is_infinite() && levels[1] < 0.0);
    }

    #[test]
    fn live_bars_span_the_quiet_to_the_loud() {
        assert_eq!(live_bar(f64::NEG_INFINITY), 0);
        assert_eq!(live_bar(-60.0), 0);
        assert_eq!(live_bar(-5.0), 100);
        assert_eq!(live_bar(0.0), 100);
        assert!(live_bar(-30.0) > 40 && live_bar(-30.0) < 60);
    }

    #[test]
    fn waveform_has_64_bars_scaled_to_the_loudest() {
        // 128 measurements: the first half quiet, the second loud.
        let db: Vec<f64> = (0..128)
            .map(|i| if i < 64 { -40.0 } else { -10.0 })
            .collect();
        let bars = bars_from_levels(&db);
        assert_eq!(bars.len(), BARS);
        assert_eq!(bars[BARS - 1], 100);
        assert!(bars[0] > 0 && bars[0] < 50);
        // Fewer measurements than bars still fill them all.
        assert_eq!(bars_from_levels(&[-10.0; 10]).len(), BARS);
        // Silence and nothing make no waveform.
        assert!(bars_from_levels(&[f64::NEG_INFINITY; 20]).is_empty());
        assert!(bars_from_levels(&[]).is_empty());
    }
}
