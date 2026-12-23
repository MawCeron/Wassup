//! The editor's canvas: an image with a crop, strokes and texts over it.

use std::cell::{Cell, RefCell};

use gtk::graphene::{Point, Rect};
use gtk::prelude::*;
use gtk::subclass::prelude::*;
use gtk::{gdk, glib, gsk, pango};

/// What the canvas calls when the user presses to write.
type TextRequest = Box<dyn Fn(f64, f64)>;

/// What the pointer does on the canvas.
#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum Tool {
    /// Nothing: the pointer does not change the image.
    None,
    Crop,
    Draw,
    Text,
}

/// Smallest side of the crop, in image pixels.
const MIN_CROP: f32 = 32.0;
/// How near the pointer must be to a crop edge to take it, in widget pixels.
const GRAB: f32 = 16.0;
/// Space around the image, in widget pixels.
const MARGIN: f32 = 12.0;
/// How long the size of the pen or text stays on show after a change.
const SAMPLE_TIME: std::time::Duration = std::time::Duration::from_millis(1200);
/// A press that moves less than this is a click, in widget pixels.
const CLICK: f64 = 4.0;

/// A region of the image, in image pixels.
#[derive(Clone, Copy, PartialEq, Debug)]
pub struct Area {
    pub x: f32,
    pub y: f32,
    pub w: f32,
    pub h: f32,
}

struct Stroke {
    color: gdk::RGBA,
    width: f32,
    points: Vec<(f32, f32)>,
}

struct Label {
    text: String,
    /// The font family; the default font when empty.
    family: String,
    color: gdk::RGBA,
    /// Height of the letters, in image pixels.
    size: f32,
    /// Top left corner, in image pixels.
    x: f32,
    y: f32,
}

/// What can be undone, newest last.
enum Action {
    Stroke,
    Text,
    Crop(Area),
    MoveText(usize, f32, f32),
}

/// What was undone and can be done again; what each holds is what undoing took away.
enum Undone {
    Stroke(Stroke),
    Text(Label),
    /// The crop that undoing replaced.
    Crop(Area),
    /// The place of a text that undoing moved back.
    MoveText(usize, f32, f32),
}

/// What a press that is going on has taken.
enum Grab {
    None,
    Stroke,
    Text(usize, f32, f32),
    Crop {
        left: bool,
        right: bool,
        top: bool,
        bottom: bool,
        from: Area,
    },
}

pub struct State {
    /// A picture, or a video while it plays.
    image: Option<gdk::Paintable>,
    crop: Area,
    strokes: Vec<Stroke>,
    labels: Vec<Label>,
    history: Vec<Action>,
    undone: Vec<Undone>,
    tool: Tool,
    color: gdk::RGBA,
    /// The font new texts are written in; the default font when empty.
    family: String,
    /// From 1 to 10; see `stroke_width` and `text_size`.
    size: f32,
    grab: Grab,
    /// Cropping keeps the crop square.
    crop_square: bool,
    /// The crop as it was when cropping began, while the user is still cropping:
    /// what Cancel goes back to, and what Apply puts in the history.
    crop_entry: Option<Area>,
    /// The size of the pen or the text is on show over the image.
    sample: bool,
    /// Tells the latest request to show the sample from an earlier one.
    sample_token: u32,
}

impl Default for State {
    fn default() -> Self {
        Self {
            image: None,
            crop: Area {
                x: 0.0,
                y: 0.0,
                w: 0.0,
                h: 0.0,
            },
            strokes: Vec::new(),
            labels: Vec::new(),
            history: Vec::new(),
            undone: Vec::new(),
            tool: Tool::None,
            color: gdk::RGBA::new(1.0, 1.0, 1.0, 1.0),
            family: String::new(),
            size: 4.0,
            grab: Grab::None,
            crop_square: false,
            crop_entry: None,
            sample: false,
            sample_token: 0,
        }
    }
}

impl State {
    fn image_size(&self) -> (f32, f32) {
        self.image.as_ref().map_or((0.0, 0.0), |i| {
            (i.intrinsic_width() as f32, i.intrinsic_height() as f32)
        })
    }

    fn short_side(&self) -> f32 {
        let (w, h) = self.image_size();
        w.min(h).max(1.0)
    }

    fn stroke_width(&self) -> f32 {
        self.size * 0.004 * self.short_side()
    }

    fn text_size(&self) -> f32 {
        self.size * 0.015 * self.short_side()
    }

    /// The part of the image on view, and where it goes on a widget of this size:
    /// the crop for drawing and writing, the whole image for cropping.
    fn view(&self, width: f32, height: f32) -> (Area, f32, f32, f32) {
        let (iw, ih) = self.image_size();
        let region = if self.tool == Tool::Crop {
            Area {
                x: 0.0,
                y: 0.0,
                w: iw,
                h: ih,
            }
        } else {
            self.crop
        };
        let room_w = (width - 2.0 * MARGIN).max(1.0);
        let room_h = (height - 2.0 * MARGIN).max(1.0);
        let scale = (room_w / region.w.max(1.0)).min(room_h / region.h.max(1.0));
        let off_x = (width - region.w * scale) / 2.0;
        let off_y = (height - region.h * scale) / 2.0;
        (region, scale, off_x, off_y)
    }
}

mod imp {
    use super::*;

    #[derive(Default)]
    pub struct Canvas {
        pub state: RefCell<State>,
        pub on_change: RefCell<Option<Box<dyn Fn()>>>,
        pub on_text: RefCell<Option<TextRequest>>,
        pub width: Cell<f32>,
        pub height: Cell<f32>,
    }

    #[glib::object_subclass]
    impl ObjectSubclass for Canvas {
        const NAME: &'static str = "WassupEditorCanvas";
        type Type = super::Canvas;
        type ParentType = gtk::Widget;
    }

    impl ObjectImpl for Canvas {}

    impl WidgetImpl for Canvas {
        fn measure(&self, orientation: gtk::Orientation, _for_size: i32) -> (i32, i32, i32, i32) {
            let natural = if orientation == gtk::Orientation::Horizontal {
                480
            } else {
                360
            };
            (200, natural, -1, -1)
        }

        fn snapshot(&self, snapshot: &gtk::Snapshot) {
            let obj = self.obj();
            let (width, height) = (obj.width() as f32, obj.height() as f32);
            self.width.set(width);
            self.height.set(height);
            let state = self.state.borrow();
            let Some(image) = state.image.clone() else {
                return;
            };
            let (region, scale, off_x, off_y) = state.view(width, height);
            snapshot.save();
            snapshot.push_clip(&Rect::new(off_x, off_y, region.w * scale, region.h * scale));
            snapshot.translate(&Point::new(off_x, off_y));
            snapshot.scale(scale, scale);
            snapshot.translate(&Point::new(-region.x, -region.y));
            paint(&obj, snapshot, &state, &image);
            snapshot.pop();
            snapshot.restore();
            if state.tool == Tool::Crop {
                paint_crop_frame(
                    snapshot,
                    &state,
                    (region, scale, off_x, off_y),
                    (width, height),
                );
            }
            if state.sample {
                paint_sample(&obj, snapshot, &state, scale, (width, height));
            }
        }
    }
}

glib::wrapper! {
    pub struct Canvas(ObjectSubclass<imp::Canvas>)
        @extends gtk::Widget,
        @implements gtk::Accessible, gtk::Buildable, gtk::ConstraintTarget;
}

/// Draws the image and what was added to it, in image pixels.
fn paint(widget: &Canvas, snapshot: &gtk::Snapshot, state: &State, image: &gdk::Paintable) {
    let (iw, ih) = state.image_size();
    image.snapshot(snapshot, f64::from(iw), f64::from(ih));
    for stroke in &state.strokes {
        let builder = gsk::PathBuilder::new();
        let (x0, y0) = stroke.points[0];
        builder.move_to(x0, y0);
        for &(x, y) in &stroke.points[1..] {
            builder.line_to(x, y);
        }
        if stroke.points.len() == 1 {
            builder.line_to(x0 + 0.01, y0); // A dot.
        }
        let line = gsk::Stroke::new(stroke.width);
        line.set_line_cap(gsk::LineCap::Round);
        line.set_line_join(gsk::LineJoin::Round);
        snapshot.append_stroke(&builder.to_path(), &line, &stroke.color);
    }
    for label in &state.labels {
        let layout = layout_of(widget, label);
        snapshot.save();
        // A soft shadow keeps text readable over any picture.
        snapshot.translate(&Point::new(
            label.x + label.size * 0.04,
            label.y + label.size * 0.04,
        ));
        snapshot.append_layout(&layout, &gdk::RGBA::new(0.0, 0.0, 0.0, 0.55));
        snapshot.translate(&Point::new(-label.size * 0.04, -label.size * 0.04));
        snapshot.append_layout(&layout, &label.color);
        snapshot.restore();
    }
}

fn layout_of(widget: &Canvas, label: &Label) -> pango::Layout {
    let layout = widget.create_pango_layout(Some(&label.text));
    let mut font = pango::FontDescription::new();
    if !label.family.is_empty() {
        font.set_family(&label.family);
    }
    font.set_weight(pango::Weight::Bold);
    font.set_absolute_size(f64::from(label.size) * f64::from(pango::SCALE));
    layout.set_font_description(Some(&font));
    layout
}

/// Dims what the crop leaves out and marks the crop's edges.
fn paint_crop_frame(
    snapshot: &gtk::Snapshot,
    state: &State,
    view: (Area, f32, f32, f32),
    size: (f32, f32),
) {
    let (_, scale, off_x, off_y) = view;
    let crop = state.crop;
    let (x, y, w, h) = (
        off_x + crop.x * scale,
        off_y + crop.y * scale,
        crop.w * scale,
        crop.h * scale,
    );
    let (iw, ih) = state.image_size();
    let (ix, iy, iwv, ihv) = (off_x, off_y, iw * scale, ih * scale);
    let dim = gdk::RGBA::new(0.0, 0.0, 0.0, 0.55);
    // Four bands around the crop.
    snapshot.append_color(&dim, &Rect::new(ix, iy, iwv, y - iy));
    snapshot.append_color(&dim, &Rect::new(ix, y + h, iwv, iy + ihv - (y + h)));
    snapshot.append_color(&dim, &Rect::new(ix, y, x - ix, h));
    snapshot.append_color(&dim, &Rect::new(x + w, y, ix + iwv - (x + w), h));
    let line = gsk::Stroke::new(2.0);
    let builder = gsk::PathBuilder::new();
    builder.add_rect(&Rect::new(x, y, w, h));
    snapshot.append_stroke(
        &builder.to_path(),
        &line,
        &gdk::RGBA::new(1.0, 1.0, 1.0, 0.95),
    );
    // Thirds, to help compose.
    let thin = gsk::Stroke::new(1.0);
    let guides = gsk::PathBuilder::new();
    for i in 1..3 {
        let f = i as f32 / 3.0;
        guides.move_to(x + w * f, y);
        guides.line_to(x + w * f, y + h);
        guides.move_to(x, y + h * f);
        guides.line_to(x + w, y + h * f);
    }
    snapshot.append_stroke(
        &guides.to_path(),
        &thin,
        &gdk::RGBA::new(1.0, 1.0, 1.0, 0.4),
    );
    let _ = size;
}

/// Shows how large the pen draws, or how large the text writes, in the middle of
/// the canvas, in the chosen color: a dot, or "Aa".
fn paint_sample(
    widget: &Canvas,
    snapshot: &gtk::Snapshot,
    state: &State,
    scale: f32,
    size: (f32, f32),
) {
    let (cx, cy) = (size.0 / 2.0, size.1 / 2.0);
    match state.tool {
        Tool::Draw => {
            let radius = (state.stroke_width() * scale / 2.0).max(0.5);
            let circle = |radius: f32| {
                let builder = gsk::PathBuilder::new();
                builder.add_circle(&Point::new(cx, cy), radius);
                builder.to_path()
            };
            // The dot is exactly the size of the pen; a thin ring just outside it,
            // light over dark, keeps it visible on any picture without changing
            // how large it looks.
            snapshot.append_fill(&circle(radius), gsk::FillRule::Winding, &state.color);
            let dark = gdk::RGBA::new(0.0, 0.0, 0.0, 0.6);
            let light = gdk::RGBA::new(1.0, 1.0, 1.0, 0.8);
            snapshot.append_stroke(&circle(radius + 1.0), &gsk::Stroke::new(1.0), &dark);
            snapshot.append_stroke(&circle(radius + 2.0), &gsk::Stroke::new(1.0), &light);
        }
        Tool::Text => {
            let label = Label {
                text: "Aa".to_owned(),
                family: state.family.clone(),
                color: state.color,
                size: state.text_size() * scale,
                x: 0.0,
                y: 0.0,
            };
            let layout = layout_of(widget, &label);
            let (w, h) = layout.pixel_size();
            snapshot.save();
            snapshot.translate(&Point::new(cx - w as f32 / 2.0, cy - h as f32 / 2.0));
            snapshot.translate(&Point::new(label.size * 0.04, label.size * 0.04));
            snapshot.append_layout(&layout, &gdk::RGBA::new(0.0, 0.0, 0.0, 0.55));
            snapshot.translate(&Point::new(-label.size * 0.04, -label.size * 0.04));
            snapshot.append_layout(&layout, &label.color);
            snapshot.restore();
        }
        _ => {}
    }
}

/// A crop made square after a resize that left it a rectangle: its side
/// follows the handle that was dragged, the edges opposite to it stay still,
/// and it stays inside the image. `handles` says which edges were dragged.
fn squared(from: Area, c: Area, handles: (bool, bool, bool, bool), image: (f32, f32)) -> Area {
    let (left, right, top, bottom) = handles;
    let (iw, ih) = image;
    let side = match (left || right, top || bottom) {
        (true, true) => c.w.max(c.h),
        (true, false) => c.w,
        _ => c.h,
    };
    let (cx, cy) = (from.x + from.w / 2.0, from.y + from.h / 2.0);
    let room_w = if left {
        from.x + from.w
    } else if right {
        iw - from.x
    } else {
        2.0 * cx.min(iw - cx)
    };
    let room_h = if top {
        from.y + from.h
    } else if bottom {
        ih - from.y
    } else {
        2.0 * cy.min(ih - cy)
    };
    let side = side.clamp(MIN_CROP, room_w.min(room_h).max(MIN_CROP));
    let x = if left {
        from.x + from.w - side
    } else if right {
        from.x
    } else {
        cx - side / 2.0
    };
    let y = if top {
        from.y + from.h - side
    } else if bottom {
        from.y
    } else {
        cy - side / 2.0
    };
    Area {
        x,
        y,
        w: side,
        h: side,
    }
}

/// The largest square that fits in a crop, in its middle.
fn centered_square(c: Area) -> Area {
    let side = c.w.min(c.h);
    Area {
        x: c.x + (c.w - side) / 2.0,
        y: c.y + (c.h - side) / 2.0,
        w: side,
        h: side,
    }
}

impl Canvas {
    pub fn new(image: impl IsA<gdk::Paintable>) -> Self {
        let canvas: Self = glib::Object::new();
        let image = image.upcast();
        {
            let mut state = canvas.imp().state.borrow_mut();
            state.image = Some(image);
            let (w, h) = state.image_size();
            state.crop = Area {
                x: 0.0,
                y: 0.0,
                w,
                h,
            };
        }
        canvas.set_hexpand(true);
        canvas.set_vexpand(true);
        canvas.set_overflow(gtk::Overflow::Hidden);
        let drag = gtk::GestureDrag::new();
        drag.connect_drag_begin(glib::clone!(
            #[weak]
            canvas,
            move |_, x, y| canvas.press(x, y)
        ));
        drag.connect_drag_update(glib::clone!(
            #[weak]
            canvas,
            move |gesture, dx, dy| {
                if let Some((x, y)) = gesture.start_point() {
                    canvas.moved(x, y, dx, dy);
                }
            }
        ));
        drag.connect_drag_end(glib::clone!(
            #[weak]
            canvas,
            move |gesture, dx, dy| {
                if let Some((x, y)) = gesture.start_point() {
                    canvas.release(x, y, dx, dy);
                }
            }
        ));
        canvas.add_controller(drag);
        canvas
    }

    pub fn set_tool(&self, tool: Tool) {
        // Moving on from cropping keeps the crop.
        if self.imp().state.borrow().tool == Tool::Crop && tool != Tool::Crop {
            self.apply_crop();
        }
        {
            let mut state = self.imp().state.borrow_mut();
            state.tool = tool;
            if tool == Tool::Crop && state.crop_entry.is_none() {
                state.crop_entry = Some(state.crop);
                if state.crop_square {
                    state.crop = centered_square(state.crop);
                }
            }
        }
        self.queue_draw();
    }

    /// Keeps the crop as it is now, so it can be undone.
    pub fn apply_crop(&self) {
        {
            let mut state = self.imp().state.borrow_mut();
            if let Some(entry) = state.crop_entry.take()
                && state.crop != entry
            {
                state.history.push(Action::Crop(entry));
                state.undone.clear();
            }
        }
        self.changed();
    }

    /// Keeps the crop square, or lets it be any shape again. Turning it on
    /// takes the largest square inside the crop.
    pub fn set_crop_square(&self, square: bool) {
        {
            let mut state = self.imp().state.borrow_mut();
            state.crop_square = square;
            if square && state.tool == Tool::Crop {
                state.crop = centered_square(state.crop);
            }
        }
        self.queue_draw();
    }

    /// The crop as it is now, in image pixels.
    pub fn crop(&self) -> Area {
        self.imp().state.borrow().crop
    }

    /// Goes back to the crop there was when cropping began.
    pub fn cancel_crop(&self) {
        {
            let mut state = self.imp().state.borrow_mut();
            if let Some(entry) = state.crop_entry.take() {
                state.crop = entry;
            }
        }
        self.changed();
    }

    pub fn set_color(&self, color: gdk::RGBA) {
        self.imp().state.borrow_mut().color = color;
    }

    /// Sets the font of the texts written from now on.
    pub fn set_family(&self, family: &str) {
        self.imp().state.borrow_mut().family = family.to_owned();
    }

    pub fn set_size(&self, size: f32) {
        self.imp().state.borrow_mut().size = size;
    }

    /// Shows the size of the pen or the text over the image for a moment, as
    /// the user changes it.
    pub fn show_sample(&self) {
        let token = {
            let mut state = self.imp().state.borrow_mut();
            state.sample = true;
            state.sample_token = state.sample_token.wrapping_add(1);
            state.sample_token
        };
        self.queue_draw();
        glib::timeout_add_local_once(
            SAMPLE_TIME,
            glib::clone!(
                #[weak(rename_to = canvas)]
                self,
                move || {
                    {
                        let mut state = canvas.imp().state.borrow_mut();
                        if state.sample_token != token {
                            return; // A newer change keeps it on show.
                        }
                        state.sample = false;
                    }
                    canvas.queue_draw();
                }
            ),
        );
    }

    /// Whether anything was done to the image: a crop, strokes or texts.
    pub fn is_edited(&self) -> bool {
        let state = self.imp().state.borrow();
        let (w, h) = state.image_size();
        !state.history.is_empty()
            || state.crop
                != (Area {
                    x: 0.0,
                    y: 0.0,
                    w,
                    h,
                })
    }

    pub fn can_redo(&self) -> bool {
        !self.imp().state.borrow().undone.is_empty()
    }

    pub fn can_undo(&self) -> bool {
        !self.imp().state.borrow().history.is_empty()
    }

    /// Calls `f` whenever what can be undone changes.
    pub fn connect_changed(&self, f: impl Fn() + 'static) {
        self.imp().on_change.replace(Some(Box::new(f)));
    }

    /// Calls `f` with where on the canvas the user pressed to write a text.
    pub fn connect_text_request(&self, f: impl Fn(f64, f64) + 'static) {
        self.imp().on_text.replace(Some(Box::new(f)));
    }

    fn changed(&self) {
        if let Some(f) = self.imp().on_change.borrow().as_ref() {
            f();
        }
        self.queue_draw();
    }

    pub fn undo(&self) {
        {
            let mut state = self.imp().state.borrow_mut();
            match state.history.pop() {
                Some(Action::Stroke) => {
                    if let Some(stroke) = state.strokes.pop() {
                        state.undone.push(Undone::Stroke(stroke));
                    }
                }
                Some(Action::Text) => {
                    if let Some(label) = state.labels.pop() {
                        state.undone.push(Undone::Text(label));
                    }
                }
                Some(Action::Crop(old)) => {
                    let current = std::mem::replace(&mut state.crop, old);
                    state.undone.push(Undone::Crop(current));
                }
                Some(Action::MoveText(i, x, y)) => {
                    if let Some(label) = state.labels.get_mut(i) {
                        let (now_x, now_y) = (label.x, label.y);
                        label.x = x;
                        label.y = y;
                        state.undone.push(Undone::MoveText(i, now_x, now_y));
                    }
                }
                None => {}
            }
        }
        self.changed();
    }

    pub fn redo(&self) {
        {
            let mut state = self.imp().state.borrow_mut();
            match state.undone.pop() {
                Some(Undone::Stroke(stroke)) => {
                    state.strokes.push(stroke);
                    state.history.push(Action::Stroke);
                }
                Some(Undone::Text(label)) => {
                    state.labels.push(label);
                    state.history.push(Action::Text);
                }
                Some(Undone::Crop(crop)) => {
                    let old = std::mem::replace(&mut state.crop, crop);
                    state.history.push(Action::Crop(old));
                }
                Some(Undone::MoveText(i, x, y)) => {
                    if let Some(label) = state.labels.get_mut(i) {
                        let (was_x, was_y) = (label.x, label.y);
                        label.x = x;
                        label.y = y;
                        state.history.push(Action::MoveText(i, was_x, was_y));
                    }
                }
                None => {}
            }
        }
        self.changed();
    }

    /// Adds a text with its top left corner at the widget point (x, y).
    pub fn add_text(&self, text: &str, x: f64, y: f64) {
        if text.trim().is_empty() {
            return;
        }
        {
            let mut state = self.imp().state.borrow_mut();
            let (ix, iy) = self.to_image(&state, x as f32, y as f32);
            let label = Label {
                text: text.to_owned(),
                family: state.family.clone(),
                color: state.color,
                size: state.text_size(),
                x: ix,
                y: iy,
            };
            state.labels.push(label);
            state.history.push(Action::Text);
            state.undone.clear();
        }
        self.changed();
    }

    fn to_image(&self, state: &State, x: f32, y: f32) -> (f32, f32) {
        let (region, scale, off_x, off_y) = state.view(self.width() as f32, self.height() as f32);
        (
            region.x + (x - off_x) / scale,
            region.y + (y - off_y) / scale,
        )
    }

    fn press(&self, x: f64, y: f64) {
        let mut state = self.imp().state.borrow_mut();
        let (px, py) = (x as f32, y as f32);
        match state.tool {
            Tool::None => {}
            Tool::Draw => {
                let (ix, iy) = self.to_image(&state, px, py);
                let stroke = Stroke {
                    color: state.color,
                    width: state.stroke_width(),
                    points: vec![(ix, iy)],
                };
                state.strokes.push(stroke);
                state.grab = Grab::Stroke;
            }
            Tool::Text => {
                let (ix, iy) = self.to_image(&state, px, py);
                let hit = (0..state.labels.len()).rev().find(|&i| {
                    let label = &state.labels[i];
                    let (_, extent) = layout_of(self, label).pixel_extents();
                    ix >= label.x
                        && ix <= label.x + extent.width() as f32
                        && iy >= label.y
                        && iy <= label.y + extent.height() as f32
                });
                state.grab = match hit {
                    Some(i) => Grab::Text(i, state.labels[i].x, state.labels[i].y),
                    None => Grab::None,
                };
            }
            Tool::Crop => {
                let (_, scale, off_x, off_y) =
                    state.view(self.width() as f32, self.height() as f32);
                let c = state.crop;
                let (left, top) = (off_x + c.x * scale, off_y + c.y * scale);
                let (right, bottom) = (left + c.w * scale, top + c.h * scale);
                let near = |a: f32, b: f32| (a - b).abs() <= GRAB;
                let inside_x = px > left - GRAB && px < right + GRAB;
                let inside_y = py > top - GRAB && py < bottom + GRAB;
                let (l, r) = (near(px, left) && inside_y, near(px, right) && inside_y);
                let (t, b) = (near(py, top) && inside_x, near(py, bottom) && inside_x);
                state.grab = if l || r || t || b {
                    Grab::Crop {
                        left: l,
                        right: r,
                        top: t,
                        bottom: b,
                        from: c,
                    }
                } else if px > left && px < right && py > top && py < bottom {
                    // Inside: moves the whole crop.
                    Grab::Crop {
                        left: true,
                        right: true,
                        top: true,
                        bottom: true,
                        from: c,
                    }
                } else {
                    Grab::None
                };
            }
        }
    }

    fn moved(&self, sx: f64, sy: f64, dx: f64, dy: f64) {
        {
            let mut state = self.imp().state.borrow_mut();
            let (iw, ih) = state.image_size();
            let (_, scale, _, _) = state.view(self.width() as f32, self.height() as f32);
            let (px, py) = ((sx + dx) as f32, (sy + dy) as f32);
            match state.grab {
                Grab::None => return,
                Grab::Stroke => {
                    let (ix, iy) = self.to_image(&state, px, py);
                    if let Some(stroke) = state.strokes.last_mut() {
                        stroke.points.push((ix, iy));
                    }
                }
                Grab::Text(i, x0, y0) => {
                    let (ddx, ddy) = (dx as f32 / scale, dy as f32 / scale);
                    if let Some(label) = state.labels.get_mut(i) {
                        label.x = x0 + ddx;
                        label.y = y0 + ddy;
                    }
                }
                Grab::Crop {
                    left,
                    right,
                    top,
                    bottom,
                    from,
                } => {
                    let (ddx, ddy) = (dx as f32 / scale, dy as f32 / scale);
                    let mut c = from;
                    if left && right && top && bottom {
                        c.x = (from.x + ddx).clamp(0.0, iw - from.w);
                        c.y = (from.y + ddy).clamp(0.0, ih - from.h);
                    } else {
                        if left {
                            let x = (from.x + ddx).clamp(0.0, from.x + from.w - MIN_CROP);
                            c.w = from.x + from.w - x;
                            c.x = x;
                        }
                        if right {
                            c.w = (from.w + ddx).clamp(MIN_CROP, iw - from.x);
                        }
                        if top {
                            let y = (from.y + ddy).clamp(0.0, from.y + from.h - MIN_CROP);
                            c.h = from.y + from.h - y;
                            c.y = y;
                        }
                        if bottom {
                            c.h = (from.h + ddy).clamp(MIN_CROP, ih - from.y);
                        }
                        if state.crop_square {
                            c = squared(from, c, (left, right, top, bottom), (iw, ih));
                        }
                    }
                    state.crop = c;
                }
            }
        }
        self.queue_draw();
    }

    fn release(&self, sx: f64, sy: f64, dx: f64, dy: f64) {
        let mut ask = false;
        {
            let mut state = self.imp().state.borrow_mut();
            let moved = dx.abs() > CLICK || dy.abs() > CLICK;
            match std::mem::replace(&mut state.grab, Grab::None) {
                Grab::Stroke => {
                    state.history.push(Action::Stroke);
                    state.undone.clear();
                }
                Grab::Text(i, x0, y0) => {
                    if moved {
                        state.history.push(Action::MoveText(i, x0, y0));
                        state.undone.clear();
                    }
                }
                // The crop waits for Apply.
                Grab::Crop { .. } => {}
                // A click on empty canvas, writing a text.
                Grab::None => ask = state.tool == Tool::Text && !moved,
            }
        }
        if ask && let Some(f) = self.imp().on_text.borrow().as_ref() {
            f(sx, sy);
        }
        self.changed();
    }

    /// The image as edited: the crop with its strokes and texts, at full size.
    pub fn export(&self) -> Option<gdk::Texture> {
        self.apply_crop();
        let state = self.imp().state.borrow();
        let image = state.image.clone()?;
        let crop = state.crop;
        let snapshot = gtk::Snapshot::new();
        snapshot.push_clip(&Rect::new(0.0, 0.0, crop.w, crop.h));
        snapshot.translate(&Point::new(-crop.x, -crop.y));
        paint(self, &snapshot, &state, &image);
        snapshot.pop();
        let node = snapshot.to_node()?;
        let renderer = self.native()?.renderer()?;
        Some(renderer.render_texture(&node, Some(&Rect::new(0.0, 0.0, crop.w, crop.h))))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn area(x: f32, y: f32, w: f32, h: f32) -> Area {
        Area { x, y, w, h }
    }

    #[test]
    fn the_largest_square_is_kept_in_the_middle() {
        assert_eq!(
            centered_square(area(10.0, 20.0, 300.0, 100.0)),
            area(110.0, 20.0, 100.0, 100.0)
        );
        assert_eq!(
            centered_square(area(0.0, 0.0, 80.0, 200.0)),
            area(0.0, 60.0, 80.0, 80.0)
        );
    }

    #[test]
    fn dragging_keeps_the_crop_square_and_inside_the_image() {
        let image = (1000.0, 800.0);
        let from = area(100.0, 100.0, 200.0, 200.0);
        // Dragging the right edge out: the width leads, the left edge stays, and
        // it grows up and down around its middle.
        let wide = area(100.0, 100.0, 350.0, 200.0);
        assert_eq!(
            squared(from, wide, (false, true, false, false), image),
            area(100.0, 25.0, 350.0, 350.0)
        );
        // Dragging the left edge: the right edge stays still.
        let left = area(50.0, 100.0, 250.0, 200.0);
        assert_eq!(
            squared(from, left, (true, false, false, false), image),
            area(50.0, 75.0, 250.0, 250.0)
        );
        // Dragging the top edge grows it sideways around its middle.
        let top = area(100.0, 40.0, 200.0, 260.0);
        assert_eq!(
            squared(from, top, (false, false, true, false), image),
            area(70.0, 40.0, 260.0, 260.0)
        );
        // A corner leads with the larger side, and keeps the opposite corner.
        let corner = area(100.0, 100.0, 300.0, 250.0);
        assert_eq!(
            squared(from, corner, (false, true, false, true), image),
            area(100.0, 100.0, 300.0, 300.0)
        );
        // It cannot grow out of the image: the room around its middle limits it.
        let big = area(100.0, 100.0, 5000.0, 200.0);
        assert_eq!(
            squared(from, big, (false, true, false, false), image),
            area(100.0, 0.0, 400.0, 400.0)
        );
        // Nor shrink below the smallest crop.
        let tiny = area(100.0, 100.0, 1.0, 200.0);
        assert_eq!(
            squared(from, tiny, (false, true, false, false), image).w,
            MIN_CROP
        );
    }
}
