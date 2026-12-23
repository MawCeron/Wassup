//! Choosing a part of a sound or a video: a bar with its whole length, where
//! the part is between two handles that can be dragged.

use super::*;
use gettextrs::gettext;

/// Shortest part that can be chosen, in seconds.
const SHORTEST: f64 = 0.5;
/// How far an arrow key moves, in seconds.
const STEP: f64 = 0.1;
/// Width of the handles, in pixels, and how near a press takes one.
const HANDLE: f64 = 8.0;
const REACH: f64 = 16.0;

/// What is being dragged.
#[derive(Clone, Copy, Debug, PartialEq)]
enum Grab {
    From,
    To,
    /// The whole part, held this far from its start.
    Part(f64),
}

pub(super) struct Trim {
    pub(super) area: gtk::DrawingArea,
    total: Cell<f64>,
    longest: Cell<f64>,
    part: Cell<(f64, f64)>,
    bars: RefCell<Vec<u8>>,
    /// The moment playing, if any.
    playing: Cell<Option<f64>>,
    changed: RefCell<Option<Rc<dyn Fn()>>>,
}

impl Trim {
    pub(super) fn new() -> Rc<Self> {
        let area = gtk::DrawingArea::builder()
            .hexpand(true)
            .content_height(40)
            .content_width(120)
            .valign(gtk::Align::Center)
            .focusable(true)
            .css_classes(["trim"])
            .tooltip_text(gettext("Drag the ends to choose a part"))
            .build();
        area.update_property(&[gtk::accessible::Property::Label(&gettext("Chosen part"))]);
        let this = Rc::new(Self {
            area: area.clone(),
            total: Cell::new(0.0),
            longest: Cell::new(0.0),
            part: Cell::new((0.0, 0.0)),
            bars: RefCell::default(),
            playing: Cell::new(None),
            changed: RefCell::default(),
        });
        area.set_draw_func(glib::clone!(
            #[weak]
            this,
            move |area, cr, width, height| this.draw(area, cr, width.into(), height.into())
        ));
        let drag = gtk::GestureDrag::new();
        let grab = Rc::new(Cell::new((Grab::From, 0.0)));
        drag.connect_drag_begin(glib::clone!(
            #[weak]
            this,
            #[strong]
            grab,
            move |drag, x, _| {
                // Or the bar it is in would move the window.
                drag.set_state(gtk::EventSequenceState::Claimed);
                this.area.grab_focus();
                let held = this.grab_at(x);
                grab.set((held, x));
                this.pull(held, x);
            }
        ));
        drag.connect_drag_update(glib::clone!(
            #[weak]
            this,
            move |_, dx, _| {
                let (held, x) = grab.get();
                this.pull(held, x + dx);
            }
        ));
        area.add_controller(drag);
        let keys = gtk::EventControllerKey::new();
        keys.connect_key_pressed(glib::clone!(
            #[weak]
            this,
            #[upgrade_or]
            glib::Propagation::Proceed,
            move |_, key, _, state| {
                let step = match key {
                    gdk::Key::Left => -STEP,
                    gdk::Key::Right => STEP,
                    _ => return glib::Propagation::Proceed,
                };
                let (from, to) = this.part.get();
                // The arrows move the part, and with Shift its end.
                if state.contains(gdk::ModifierType::SHIFT_MASK) {
                    this.choose(Grab::To, to + step);
                } else {
                    this.choose(Grab::Part(0.0), from + step);
                }
                glib::Propagation::Stop
            }
        ));
        area.add_controller(keys);
        this
    }

    /// Starts over with something this long, of which up to `longest` seconds
    /// can be chosen.
    pub(super) fn reset(&self, total: f64, longest: f64, bars: Vec<u8>) {
        self.total.set(total);
        self.longest.set(longest);
        self.bars.replace(bars);
        self.playing.set(None);
        self.part.set((0.0, total.min(longest)));
        self.area.queue_draw();
    }

    /// Shows how loud each moment is.
    pub(super) fn set_bars(&self, bars: Vec<u8>) {
        self.bars.replace(bars);
        self.area.queue_draw();
    }

    /// Changes how many seconds can be chosen, and shortens the part to them.
    pub(super) fn limit(&self, longest: f64) {
        self.longest.set(longest);
        let (from, to) = self.part.get();
        if to - from > longest {
            self.choose(Grab::To, from + longest);
        }
    }

    /// The part chosen, from and to, in seconds.
    pub(super) fn part(&self) -> (f64, f64) {
        self.part.get()
    }

    pub(super) fn connect_changed(&self, f: impl Fn() + 'static) {
        self.changed.replace(Some(Rc::new(f)));
    }

    pub(super) fn set_playing(&self, at: Option<f64>) {
        self.playing.set(at);
        self.area.queue_draw();
    }

    fn choose(&self, grab: Grab, at: f64) {
        let new = moved(
            self.total.get(),
            self.longest.get(),
            self.part.get(),
            grab,
            at,
        );
        if new != self.part.replace(new) {
            self.area.queue_draw();
            let changed = self.changed.borrow().clone();
            if let Some(changed) = changed {
                changed();
            }
        }
    }

    fn pull(&self, grab: Grab, x: f64) {
        self.choose(grab, self.time_at(x));
    }

    fn span(&self) -> f64 {
        (f64::from(self.area.width()) - 2.0 * HANDLE).max(1.0)
    }

    fn x_at(&self, seconds: f64) -> f64 {
        HANDLE + seconds / self.total.get().max(0.001) * self.span()
    }

    fn time_at(&self, x: f64) -> f64 {
        (x - HANDLE) / self.span() * self.total.get()
    }

    /// What a press takes: the nearest handle, or the part between them. A
    /// press outside brings the middle of the part there.
    fn grab_at(&self, x: f64) -> Grab {
        let (from, to) = self.part.get();
        let (left, right) = (self.x_at(from), self.x_at(to));
        // Between handles that are close together there is still a middle.
        let reach = REACH.min((right - left) / 3.0);
        if x > left + reach && x < right - reach {
            Grab::Part(self.time_at(x) - from)
        } else if (left - REACH..=left + reach).contains(&x) {
            Grab::From
        } else if (right - reach..=right + REACH).contains(&x) {
            Grab::To
        } else {
            Grab::Part((to - from) / 2.0)
        }
    }

    fn draw(&self, area: &gtk::DrawingArea, cr: &gtk::cairo::Context, width: f64, height: f64) {
        let style = adw::StyleManager::default();
        let accent = style.accent_color().to_standalone_rgba(style.is_dark());
        let base = area.color();
        let paint = |c: &gdk::RGBA, alpha: f64| {
            cr.set_source_rgba(
                f64::from(c.red()),
                f64::from(c.green()),
                f64::from(c.blue()),
                alpha,
            );
        };
        let (from, to) = self.part.get();
        let (left, right) = (self.x_at(from), self.x_at(to));
        paint(&base, 0.08);
        cr.rectangle(0.0, 0.0, width, height);
        cr.fill().ok();
        paint(&accent, 0.2);
        cr.rectangle(left, 0.0, right - left, height);
        cr.fill().ok();
        let bars = self.bars.borrow();
        let step = self.span() / bars.len().max(1) as f64;
        cr.set_line_width(2.0);
        cr.set_line_cap(gtk::cairo::LineCap::Round);
        for (i, &value) in bars.iter().enumerate() {
            let x = HANDLE + (i as f64 + 0.5) * step;
            let half = (height - 12.0) * f64::from(value.min(100)) / 200.0;
            if x >= left && x <= right {
                paint(&accent, 1.0);
            } else {
                paint(&base, 0.4);
            }
            cr.move_to(x, height / 2.0 - half);
            cr.line_to(x, height / 2.0 + half);
            cr.stroke().ok();
        }
        paint(&accent, 1.0);
        cr.rectangle(left - HANDLE, 0.0, HANDLE, height);
        cr.rectangle(right, 0.0, HANDLE, height);
        cr.rectangle(left, 0.0, right - left, 2.0);
        cr.rectangle(left, height - 2.0, right - left, 2.0);
        cr.fill().ok();
        if let Some(at) = self.playing.get() {
            paint(&base, 1.0);
            cr.rectangle(self.x_at(at) - 1.0, 0.0, 2.0, height);
            cr.fill().ok();
        }
    }
}

/// How long a part is, in words.
pub(super) fn seconds_text(part: (f64, f64)) -> String {
    // TRANSLATORS: {} is a length in seconds, such as 3.5.
    gettext("{} s").replace("{}", &format!("{:.1}", part.1 - part.0))
}

/// The part after moving what is held to a moment: it stays inside, and
/// neither too short nor too long.
fn moved(total: f64, longest: f64, part: (f64, f64), grab: Grab, at: f64) -> (f64, f64) {
    if total <= SHORTEST {
        return (0.0, total);
    }
    let longest = longest.clamp(SHORTEST, total);
    let (from, to) = part;
    match grab {
        Grab::From => {
            let from = at.clamp(0.0, total - SHORTEST);
            (from, to.clamp(from + SHORTEST, total.min(from + longest)))
        }
        Grab::To => {
            let to = at.clamp(SHORTEST, total);
            (from.clamp((to - longest).max(0.0), to - SHORTEST), to)
        }
        Grab::Part(held) => {
            let length = (to - from).min(total);
            let from = (at - held).clamp(0.0, total - length);
            (from, from + length)
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_part_stays_inside_and_within_its_limits() {
        let go = |part, grab, at| moved(20.0, 5.0, part, grab, at);
        assert_eq!(go((0.0, 5.0), Grab::From, 2.0), (2.0, 5.0));
        // Pulling an end too far brings the other along.
        assert_eq!(go((10.0, 12.0), Grab::From, 4.0), (4.0, 9.0));
        assert_eq!(go((10.0, 12.0), Grab::To, 18.0), (13.0, 18.0));
        assert_eq!(go((10.0, 12.0), Grab::From, 15.0), (15.0, 15.5));
        assert_eq!(go((10.0, 12.0), Grab::From, 99.0), (19.5, 20.0));
        assert_eq!(go((10.0, 12.0), Grab::To, -3.0), (0.0, 0.5));
        // Moving it whole keeps its length.
        assert_eq!(go((10.0, 12.0), Grab::Part(1.0), 0.0), (0.0, 2.0));
        assert_eq!(go((10.0, 12.0), Grab::Part(1.0), 50.0), (18.0, 20.0));
        // Something very short is taken whole.
        assert_eq!(moved(0.3, 5.0, (0.0, 0.3), Grab::From, 0.2), (0.0, 0.3));
    }
}
