//! Choosing a part of a sound or a video: a bar with its whole length, where
//! the part is between two handles that can be dragged. A long one can be
//! zoomed in, to choose more precisely.

use super::*;
use gettextrs::gettext;

/// Shortest part that can be chosen, in seconds.
const SHORTEST: f64 = 0.5;
/// The least that zooming in shows, in seconds.
const CLOSEST: f64 = 2.0;
/// How much closer each press or turn of the wheel zooms.
const ZOOM: f64 = 1.5;
/// How often the view moves while something is held past its edge, and how
/// much of it each time.
const PAN_EVERY: std::time::Duration = std::time::Duration::from_millis(30);
const PAN: f64 = 0.02;
/// How far an arrow key moves with all of it in view, in seconds.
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
    /// The bar, with what zooms and moves its view.
    pub(super) widget: gtk::Box,
    area: gtk::DrawingArea,
    /// The seconds in view: its value is where they start and its page, how
    /// many they are.
    view: gtk::Adjustment,
    scroll: gtk::Scrollbar,
    zooms: gtk::Box,
    zoom_in: gtk::Button,
    zoom_out: gtk::Button,
    /// What was dragged last, which the zoom buttons zoom on.
    held: Cell<Grab>,
    /// Where the pointer is while dragging, and where it was pressed.
    pointer: Cell<Option<(f64, f64)>>,
    /// Where the pointer was last over the bar.
    last_x: Cell<f64>,
    total: Cell<f64>,
    longest: Cell<f64>,
    part: Cell<(f64, f64)>,
    sound: RefCell<Option<Rc<Sound>>>,
    /// How loud the sound in view is, and its seconds.
    bars: RefCell<(Vec<u8>, f64, f64)>,
    /// The moment playing, if any.
    playing: Cell<Option<f64>>,
    changed: RefCell<Option<Rc<dyn Fn()>>>,
}

impl Trim {
    pub(super) fn new() -> Rc<Self> {
        let area = gtk::DrawingArea::builder()
            .hexpand(true)
            .content_height(40)
            .content_width(80)
            .valign(gtk::Align::Center)
            .focusable(true)
            .css_classes(["trim"])
            .tooltip_text(gettext("Drag the ends to choose a part"))
            .build();
        area.update_property(&[gtk::accessible::Property::Label(&gettext("Chosen part"))]);
        let view = gtk::Adjustment::default();
        let scroll = gtk::Scrollbar::new(gtk::Orientation::Horizontal, Some(&view));
        scroll.update_property(&[gtk::accessible::Property::Label(&gettext("Part in view"))]);
        let bar = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .valign(gtk::Align::Center)
            .build();
        bar.append(&area);
        bar.append(&scroll);
        let button = |icon: &str, label: &str| {
            gtk::Button::builder()
                .icon_name(icon)
                .tooltip_text(label)
                .css_classes(["circular", "flat"])
                .build()
        };
        let zoom_out = button("wassup-zoom-out-symbolic", &gettext("Zoom Out"));
        let zoom_in = button("wassup-zoom-in-symbolic", &gettext("Zoom In"));
        let zooms = gtk::Box::builder().valign(gtk::Align::Center).build();
        zooms.append(&zoom_out);
        zooms.append(&zoom_in);
        let widget = gtk::Box::builder().spacing(8).hexpand(true).build();
        widget.append(&bar);
        widget.append(&zooms);
        let this = Rc::new(Self {
            widget,
            area: area.clone(),
            view,
            scroll,
            zooms,
            zoom_in,
            zoom_out,
            held: Cell::new(Grab::From),
            pointer: Cell::new(None),
            last_x: Cell::new(0.0),
            total: Cell::new(0.0),
            longest: Cell::new(0.0),
            part: Cell::new((0.0, 0.0)),
            sound: RefCell::default(),
            bars: RefCell::default(),
            playing: Cell::new(None),
            changed: RefCell::default(),
        });
        this.show_view();
        for (button, factor) in [(&this.zoom_out, 1.0 / ZOOM), (&this.zoom_in, ZOOM)] {
            button.connect_clicked(glib::clone!(
                #[weak]
                this,
                move |_| this.zoom_on_held(factor)
            ));
        }
        this.view.connect_value_changed(glib::clone!(
            #[weak]
            this,
            move |_| this.show_view()
        ));
        this.connect_wheel();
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
                this.held.set(match held {
                    Grab::Part(_) => Grab::Part(0.0),
                    end => end,
                });
                this.pull(held, x);
                this.pointer.set(Some((x, x)));
                this.follow_pointer(held);
            }
        ));
        drag.connect_drag_update(glib::clone!(
            #[weak]
            this,
            move |_, dx, _| {
                let (held, x) = grab.get();
                this.pointer.set(Some((x + dx, x)));
                this.pull(held, x + dx);
            }
        ));
        drag.connect_end(glib::clone!(
            #[weak]
            this,
            move |_, _| this.pointer.set(None)
        ));
        area.add_controller(drag);
        let keys = gtk::EventControllerKey::new();
        keys.connect_key_pressed(glib::clone!(
            #[weak]
            this,
            #[upgrade_or]
            glib::Propagation::Proceed,
            move |_, key, _, state| {
                let step = this.step();
                let step = match key {
                    gdk::Key::Left => -step,
                    gdk::Key::Right => step,
                    gdk::Key::plus | gdk::Key::equal | gdk::Key::KP_Add => {
                        this.zoom_on_held(ZOOM);
                        return glib::Propagation::Stop;
                    }
                    gdk::Key::minus | gdk::Key::KP_Subtract => {
                        this.zoom_on_held(1.0 / ZOOM);
                        return glib::Propagation::Stop;
                    }
                    _ => return glib::Propagation::Proceed,
                };
                let (from, to) = this.part.get();
                // The arrows move the part, and with Shift its end.
                if state.contains(gdk::ModifierType::SHIFT_MASK) {
                    this.held.set(Grab::To);
                    this.choose(Grab::To, to + step);
                } else {
                    this.held.set(Grab::From);
                    this.choose(Grab::Part(0.0), from + step);
                }
                this.reveal_held();
                glib::Propagation::Stop
            }
        ));
        area.add_controller(keys);
        this
    }

    /// Starts over with something this long, of which up to `longest` seconds
    /// can be chosen, and all of it in view.
    pub(super) fn reset(&self, total: f64, longest: f64, sound: Option<Rc<Sound>>) {
        self.total.set(total);
        self.longest.set(longest);
        self.sound.replace(sound);
        self.playing.set(None);
        self.held.set(Grab::From);
        self.part.set((0.0, total.min(longest)));
        self.see(0.0, total);
    }

    /// Shows how loud each moment is.
    pub(super) fn set_sound(&self, sound: Rc<Sound>) {
        self.sound.replace(Some(sound));
        self.show_view();
    }

    /// Lets the wheel and the touchpad zoom, with Ctrl or a pinch, and move
    /// the view.
    fn connect_wheel(self: &Rc<Self>) {
        let pointer = gtk::EventControllerMotion::new();
        let wheel = gtk::EventControllerScroll::new(gtk::EventControllerScrollFlags::BOTH_AXES);
        wheel.connect_scroll(glib::clone!(
            #[weak(rename_to = this)]
            self,
            #[upgrade_or]
            glib::Propagation::Proceed,
            move |wheel, dx, dy| {
                // A touchpad counts in pixels, and a wheel in turns.
                let pixels = wheel.unit() == gdk::ScrollUnit::Surface;
                let zooms = wheel
                    .current_event_state()
                    .contains(gdk::ModifierType::CONTROL_MASK);
                if zooms && this.can_zoom() {
                    let turns = if pixels { dy / 50.0 } else { dy };
                    this.zoom(ZOOM.powf(-turns), this.time_at(this.last_x.get()));
                } else if !zooms && this.zoomed() {
                    let (_, length) = this.seen();
                    let moved = if pixels {
                        (dx + dy) / this.span()
                    } else {
                        (dx + dy) * 0.1
                    };
                    this.view.set_value(this.view.value() + moved * length);
                } else {
                    return glib::Propagation::Proceed;
                }
                glib::Propagation::Stop
            }
        ));
        self.area.add_controller(wheel);
        pointer.connect_motion(glib::clone!(
            #[weak(rename_to = this)]
            self,
            move |_, x, _| this.last_x.set(x)
        ));
        self.area.add_controller(pointer);
        let pinch = gtk::GestureZoom::new();
        let scale = Rc::new(Cell::new(1.0));
        pinch.connect_begin(glib::clone!(
            #[strong]
            scale,
            move |_, _| scale.set(1.0)
        ));
        pinch.connect_scale_changed(glib::clone!(
            #[weak(rename_to = this)]
            self,
            move |pinch, now| {
                if this.can_zoom() {
                    let x = pinch
                        .bounding_box_center()
                        .map_or_else(|| this.last_x.get(), |(x, _)| x);
                    this.zoom(now / scale.replace(now), this.time_at(x));
                }
            }
        ));
        self.area.add_controller(pinch);
    }

    /// Where the view starts, and how many seconds it shows.
    fn seen(&self) -> (f64, f64) {
        (self.view.value(), self.view.page_size())
    }

    fn zoomed(&self) -> bool {
        self.view.page_size() < self.total.get()
    }

    /// Only what does not fit whole in the sticker is worth a closer look.
    fn can_zoom(&self) -> bool {
        self.total.get() > self.longest.get().max(CLOSEST)
    }

    fn step(&self) -> f64 {
        if self.zoomed() {
            (self.view.page_size() / 100.0).min(STEP)
        } else {
            STEP
        }
    }

    /// Shows these seconds.
    fn see(&self, start: f64, length: f64) {
        self.view.configure(
            start,
            0.0,
            self.total.get(),
            length / 10.0,
            length * 0.9,
            length,
        );
        self.show_view();
    }

    /// Zooms in, or out with less than 1, leaving a moment where it is.
    fn zoom(&self, factor: f64, on: f64) {
        let (start, length) = zoomed(self.total.get(), self.seen(), factor, on);
        self.see(start, length);
    }

    /// The moment held last.
    fn held_at(&self) -> f64 {
        let (from, to) = self.part.get();
        match self.held.get() {
            Grab::From => from,
            Grab::To => to,
            Grab::Part(_) => (from + to) / 2.0,
        }
    }

    /// Zooms on the moment held last, or on the middle if it is not in view.
    fn zoom_on_held(&self, factor: f64) {
        if self.can_zoom() {
            let (at, (start, length)) = (self.held_at(), self.seen());
            let seen = (start..=start + length).contains(&at);
            self.zoom(factor, if seen { at } else { start + length / 2.0 });
        }
    }

    /// Moves the view, if needed, to where the moment held last is.
    fn reveal_held(&self) {
        let (at, (start, length)) = (self.held_at(), self.seen());
        if at < start || at > start + length {
            self.view.set_value(at - length / 2.0);
        }
    }

    /// While something is dragged past an edge of the view, moves the view.
    fn follow_pointer(self: &Rc<Self>, held: Grab) {
        let this = Rc::downgrade(self);
        glib::timeout_add_local(PAN_EVERY, move || {
            let Some(this) = this.upgrade() else {
                return glib::ControlFlow::Break;
            };
            let Some((x, pressed)) = this.pointer.get() else {
                return glib::ControlFlow::Break;
            };
            let width = f64::from(this.area.width());
            let way = if x <= HANDLE && x < pressed {
                -1.0
            } else if x >= width - HANDLE && x > pressed {
                1.0
            } else {
                return glib::ControlFlow::Continue;
            };
            let (start, length) = this.seen();
            this.view.set_value(start + way * PAN * length);
            this.pull(held, x);
            glib::ControlFlow::Continue
        });
    }

    /// Draws what is in view, and what can be done with it.
    fn show_view(&self) {
        let (start, length) = self.seen();
        // A video can outlast its sound.
        let bars = self.sound.borrow().as_ref().map(|sound| {
            let (from, to) = (
                start.min(sound.seconds),
                (start + length).min(sound.seconds),
            );
            (sound.bars_in_whole(from, to), from, to)
        });
        self.bars.replace(bars.unwrap_or_default());
        self.zooms.set_visible(self.can_zoom());
        self.scroll.set_visible(self.can_zoom());
        // It keeps its place, so that zooming does not move everything.
        self.scroll
            .set_opacity(if self.zoomed() { 1.0 } else { 0.0 });
        self.scroll.set_sensitive(self.zoomed());
        self.zoom_out.set_sensitive(self.zoomed());
        self.zoom_in.set_sensitive(length > CLOSEST);
        self.area.queue_draw();
    }

    /// Changes how many seconds can be chosen, and shortens the part to them.
    pub(super) fn limit(&self, longest: f64) {
        self.longest.set(longest);
        self.show_view();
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
        // Past the edge of the view, the view moves instead.
        let x = x.clamp(HANDLE, HANDLE + self.span());
        self.choose(grab, self.time_at(x));
    }

    fn span(&self) -> f64 {
        (f64::from(self.area.width()) - 2.0 * HANDLE).max(1.0)
    }

    fn x_at(&self, seconds: f64) -> f64 {
        let (start, length) = self.seen();
        HANDLE + (seconds - start) / length.max(0.001) * self.span()
    }

    fn time_at(&self, x: f64) -> f64 {
        let (start, length) = self.seen();
        start + (x - HANDLE) / self.span() * length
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
        let (bars, first, last) = &*self.bars.borrow();
        let first = self.x_at(*first);
        let step = (self.x_at(*last) - first) / bars.len().max(1) as f64;
        cr.set_line_width(2.0);
        cr.set_line_cap(gtk::cairo::LineCap::Round);
        for (i, &value) in bars.iter().enumerate() {
            let x = first + (i as f64 + 0.5) * step;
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

/// The view, its start and its length, after zooming on a moment, which stays
/// in the same place if it can.
fn zoomed(total: f64, view: (f64, f64), factor: f64, on: f64) -> (f64, f64) {
    let (start, length) = view;
    let new = (length / factor).clamp(CLOSEST.min(total), total);
    let place = (on - start) / length.max(0.001);
    ((on - place * new).clamp(0.0, total - new), new)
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
    fn zooming_keeps_the_moment_in_its_place() {
        assert_eq!(zoomed(100.0, (0.0, 100.0), 2.0, 50.0), (25.0, 50.0));
        assert_eq!(zoomed(100.0, (0.0, 100.0), 2.0, 0.0), (0.0, 50.0));
        // Neither closer than the limit nor past the ends.
        assert_eq!(zoomed(100.0, (10.0, 3.0), 9.0, 10.0), (10.0, CLOSEST));
        assert_eq!(zoomed(100.0, (90.0, 10.0), 0.5, 90.0), (80.0, 20.0));
        assert_eq!(zoomed(100.0, (90.0, 10.0), 0.01, 95.0), (0.0, 100.0));
    }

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
