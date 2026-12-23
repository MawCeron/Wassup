//! Editing an image before it is sent: crop, draw and write on it. The tools
//! are part of the preview of what is about to be sent, as in WhatsApp Web.
//!
//! The edit works on a copy: the original file is never changed.

mod canvas;

pub(super) use canvas::Canvas;
use canvas::Tool;

use super::*;
use gettextrs::gettext;

/// Longest side of the image being edited, in pixels. Photos from a camera
/// are larger; WhatsApp shrinks them to about this when they are sent.
pub(super) const EDIT_SIDE: i32 = 2048;

/// How large the editor's dialogs ask to be: more than any window, so they take
/// all the room the window gives, as the viewer of WhatsApp Web does.
pub(super) const FILL: i32 = 4096;

/// The tools to edit the image on show: which one is chosen, its color and
/// size, and undo. One set serves every image of a preview. Its parts go in
/// the dialog's header bar and under it.
pub(super) struct EditTools {
    /// Crop, draw and write; for the middle of the header bar.
    pub(super) tools: gtk::Box,
    /// Undo and redo, for the start of the header bar.
    pub(super) undo: gtk::Button,
    pub(super) redo: gtk::Button,
    /// The color and size, which appear while drawing or writing.
    pub(super) options: gtk::Revealer,
    /// At most one is on; none leaves the image be.
    buttons: Vec<(Tool, gtk::ToggleButton)>,
    color: gtk::ColorDialogButton,
    /// The font of the texts; shown while writing.
    font: gtk::FontDialogButton,
    /// Cancel and Apply, shown while cropping.
    crop_actions: gtk::Box,
    /// Keeps the crop square, for stickers.
    square: gtk::ToggleButton,
    size: gtk::Scale,
    /// The canvas the tools act on.
    current: RefCell<glib::WeakRef<Canvas>>,
}

impl EditTools {
    /// `square` offers to keep the crop square, which a sticker needs.
    pub(super) fn new(square: bool) -> Rc<Self> {
        let tools = gtk::Box::builder().css_classes(["linked"]).build();
        let buttons: Vec<(Tool, gtk::ToggleButton)> = [
            (Tool::Crop, "wassup-crop-symbolic", gettext("Crop")),
            (Tool::Draw, "wassup-draw-symbolic", gettext("Draw")),
            (Tool::Text, "wassup-text-symbolic", gettext("Text")),
        ]
        .into_iter()
        .map(|(tool, icon, label)| {
            let button = gtk::ToggleButton::builder()
                .icon_name(icon)
                .tooltip_text(label)
                .build();
            tools.append(&button);
            (tool, button)
        })
        .collect();
        let color = gtk::ColorDialogButton::new(Some(gtk::ColorDialog::new()));
        color.set_rgba(&gdk::RGBA::new(1.0, 1.0, 1.0, 1.0));
        color.set_tooltip_text(Some(&gettext("Color")));
        // Only the family: the size is the slider's.
        let font = gtk::FontDialogButton::new(Some(gtk::FontDialog::new()));
        font.set_level(gtk::FontLevel::Family);
        font.set_tooltip_text(Some(&gettext("Font")));
        font.set_visible(false);
        let crop_actions = gtk::Box::builder()
            .spacing(6)
            .hexpand(true)
            .halign(gtk::Align::End)
            .visible(false)
            .build();
        let keep_square = gtk::ToggleButton::builder()
            .label("1:1")
            .tooltip_text(gettext("Keep the crop square"))
            .visible(square)
            .build();
        let cancel_crop = gtk::Button::builder()
            .icon_name("wassup-close-symbolic")
            .tooltip_text(gettext("Cancel"))
            .build();
        let apply_crop = gtk::Button::builder()
            .icon_name("wassup-tick-symbolic")
            .tooltip_text(gettext("Apply"))
            .css_classes(["suggested-action"])
            .build();
        crop_actions.append(&keep_square);
        crop_actions.append(&cancel_crop);
        crop_actions.append(&apply_crop);
        let size = gtk::Scale::with_range(gtk::Orientation::Horizontal, 1.0, 10.0, 1.0);
        size.set_value(4.0);
        size.set_hexpand(true);
        size.set_draw_value(false);
        size.update_property(&[gtk::accessible::Property::Label(&gettext("Size"))]);
        let undo = gtk::Button::builder()
            .icon_name("wassup-undo-symbolic")
            .tooltip_text(gettext("Undo"))
            .sensitive(false)
            .build();
        let redo = gtk::Button::builder()
            .icon_name("wassup-redo-symbolic")
            .tooltip_text(gettext("Redo"))
            .sensitive(false)
            .build();
        let row = gtk::Box::builder()
            .spacing(12)
            .margin_start(12)
            .margin_end(12)
            .margin_top(6)
            .margin_bottom(6)
            .build();
        row.append(&color);
        row.append(&font);
        row.append(&size);
        row.append(&crop_actions);
        let options = gtk::Revealer::builder()
            .child(&row)
            .transition_type(gtk::RevealerTransitionType::SlideDown)
            .build();
        let this = Rc::new(Self {
            tools,
            undo,
            redo,
            options,
            buttons,
            color,
            font,
            crop_actions,
            square: keep_square,
            size,
            current: RefCell::default(),
        });
        for (tool, button) in &this.buttons {
            let tool = *tool;
            button.connect_toggled(glib::clone!(
                #[weak]
                this,
                move |button| {
                    if button.is_active() {
                        // Choosing one turns the others off.
                        for (other, b) in &this.buttons {
                            if *other != tool {
                                b.set_active(false);
                            }
                        }
                    }
                    let tool = this.tool();
                    // The color and size matter to the pen and the text only.
                    this.show_options(tool);
                    if let Some(canvas) = this.current.borrow().upgrade() {
                        canvas.set_tool(tool);
                    }
                }
            ));
        }
        this.color.connect_rgba_notify(glib::clone!(
            #[weak]
            this,
            move |button| {
                if let Some(canvas) = this.current.borrow().upgrade() {
                    canvas.set_color(button.rgba());
                    canvas.show_sample();
                }
            }
        ));
        this.font.connect_font_desc_notify(glib::clone!(
            #[weak]
            this,
            move |_| {
                if let Some(canvas) = this.current.borrow().upgrade() {
                    canvas.set_family(&this.family());
                    canvas.show_sample();
                }
            }
        ));
        this.size.connect_value_changed(glib::clone!(
            #[weak]
            this,
            move |scale| {
                if let Some(canvas) = this.current.borrow().upgrade() {
                    canvas.set_size(scale.value() as f32);
                    canvas.show_sample();
                }
            }
        ));
        this.undo.connect_clicked(glib::clone!(
            #[weak]
            this,
            move |_| {
                if let Some(canvas) = this.current.borrow().upgrade() {
                    canvas.undo();
                }
            }
        ));
        this.square.connect_toggled(glib::clone!(
            #[weak]
            this,
            move |button| {
                if let Some(canvas) = this.current.borrow().upgrade() {
                    canvas.set_crop_square(button.is_active());
                }
            }
        ));
        cancel_crop.connect_clicked(glib::clone!(
            #[weak]
            this,
            move |_| {
                if let Some(canvas) = this.current.borrow().upgrade() {
                    canvas.cancel_crop();
                }
                this.clear_tool();
            }
        ));
        apply_crop.connect_clicked(glib::clone!(
            #[weak]
            this,
            move |_| {
                if let Some(canvas) = this.current.borrow().upgrade() {
                    canvas.apply_crop();
                }
                this.clear_tool();
            }
        ));
        this.redo.connect_clicked(glib::clone!(
            #[weak]
            this,
            move |_| {
                if let Some(canvas) = this.current.borrow().upgrade() {
                    canvas.redo();
                }
            }
        ));
        this
    }

    /// The family of the chosen font, empty for the default.
    fn family(&self) -> String {
        self.font
            .font_desc()
            .and_then(|desc| desc.family().map(|f| f.to_string()))
            .unwrap_or_default()
    }

    /// Shows what the chosen tool needs: color and size for the pen, those and
    /// the font for text, and Cancel and Apply for the crop.
    fn show_options(&self, tool: Tool) {
        self.options.set_reveal_child(tool != Tool::None);
        let writing = matches!(tool, Tool::Draw | Tool::Text);
        self.color.set_visible(writing);
        self.size.set_visible(writing);
        self.font.set_visible(tool == Tool::Text);
        self.crop_actions.set_visible(tool == Tool::Crop);
    }

    /// Turns every tool off, which leaves the image be.
    fn clear_tool(&self) {
        for (_, button) in &self.buttons {
            button.set_active(false);
        }
    }

    fn tool(&self) -> Tool {
        self.buttons
            .iter()
            .find(|(_, button)| button.is_active())
            .map_or(Tool::None, |(tool, _)| *tool)
    }

    /// Points the tools at a canvas, which takes the chosen tool, color and size.
    pub(super) fn attach(self: &Rc<Self>, canvas: &Canvas) {
        self.current.replace(canvas.downgrade());
        canvas.set_crop_square(self.square.is_active());
        canvas.set_tool(self.tool());
        self.show_options(self.tool());
        canvas.set_family(&self.family());
        canvas.set_color(self.color.rgba());
        canvas.set_size(self.size.value() as f32);
        self.undo.set_sensitive(canvas.can_undo());
        self.redo.set_sensitive(canvas.can_redo());
        canvas.connect_changed(glib::clone!(
            #[weak(rename_to = this)]
            self,
            #[weak]
            canvas,
            move || {
                this.undo.set_sensitive(canvas.can_undo());
                this.redo.set_sensitive(canvas.can_redo());
            }
        ));
        canvas.connect_text_request(glib::clone!(
            #[weak]
            canvas,
            move |x, y| ask_text(&canvas, x, y)
        ));
    }
}

impl Window {
    /// Opens an image to make a sticker from: it is edited, and Send makes the
    /// sticker from the edit and sends it.
    pub(super) fn edit_sticker(self: &Rc<Self>, path: &str) {
        let (ui, path) = (self.clone(), path.to_owned());
        glib::spawn_future_local(async move {
            let Some(texture) = decode_texture(&path, EDIT_SIDE, EDIT_SIDE).await else {
                return ui.toast(&gettext("Couldn't open the image"));
            };
            let canvas = Canvas::new(texture);
            let tools = EditTools::new(true);
            tools.attach(&canvas);
            let send = gtk::Button::builder()
                .icon_name("wassup-send-symbolic")
                .tooltip_text(gettext("Send"))
                .build();
            let header = adw::HeaderBar::new();
            header.set_title_widget(Some(&tools.tools));
            header.pack_start(&tools.undo);
            header.pack_start(&tools.redo);
            header.pack_end(&send);
            let view = adw::ToolbarView::new();
            view.add_top_bar(&header);
            view.add_top_bar(&tools.options);
            view.set_content(Some(&canvas));
            let sound = SoundBar::new(IMAGE_SOUND);
            sound.hold(&send);
            view.add_bottom_bar(&sound.stack);
            let dialog = adw::Dialog::builder()
                .title(gettext("Create a Sticker"))
                .content_width(FILL)
                .content_height(FILL)
                .child(&view)
                .build();
            dialog.connect_closed(glib::clone!(
                #[strong]
                sound,
                move |_| sound.stop()
            ));
            // Outside the macro, where the translation tools find it.
            let save_failed = gettext("Couldn't save the edited image");
            send.connect_clicked(glib::clone!(
                #[strong]
                save_failed,
                #[weak]
                canvas,
                #[weak]
                dialog,
                #[strong]
                ui,
                #[strong]
                tools,
                move |send| {
                    let _keep = &tools;
                    let Some(edited) = save_edit(&canvas) else {
                        return ui.toast(&save_failed);
                    };
                    send.set_sensitive(false);
                    let (ui, sound, send) = (ui.clone(), sound.clone(), send.clone());
                    glib::spawn_future_local(async move {
                        let encoded = sound.encoded().await;
                        send.set_sensitive(true);
                        let sound = match encoded {
                            Ok(encoded) => encoded,
                            Err(e) => return sound.fail(&e),
                        };
                        dialog.close();
                        match crate::sticker::from_file(std::path::Path::new(&edited)).await {
                            Ok(webp) => ui.send_new_sticker(&webp, sound),
                            Err(e) => ui.sticker_failed(&e),
                        }
                    });
                }
            ));
            dialog.present(Some(&ui.window));
        });
    }
}

/// Longest sound of a sticker made from an image, in seconds.
const IMAGE_SOUND: f64 = 10.0;

/// Asks what to write, in a popover at (x, y) of the canvas.
fn ask_text(canvas: &Canvas, x: f64, y: f64) {
    let entry = gtk::Entry::builder()
        .placeholder_text(gettext("Write something"))
        .width_chars(20)
        .build();
    let popover = gtk::Popover::builder().child(&entry).build();
    popover.set_parent(canvas);
    popover.set_pointing_to(Some(&gdk::Rectangle::new(x as i32, y as i32, 1, 1)));
    entry.connect_activate(glib::clone!(
        #[weak]
        canvas,
        #[weak]
        popover,
        move |entry| {
            canvas.add_text(&entry.text(), x, y);
            popover.popdown();
        }
    ));
    // A popover lives on its parent until removed.
    popover.connect_closed(|popover| {
        let popover = popover.clone();
        glib::idle_add_local_once(move || popover.unparent());
    });
    popover.popup();
    entry.grab_focus();
}

/// Writes the edited image as a PNG where the daemon can read it, and gives
/// its path.
pub(super) fn save_edit(canvas: &Canvas) -> Option<String> {
    let texture = canvas.export()?;
    let dir = outgoing_dir();
    let file = dir.join(format!("edited-{}.png", glib::monotonic_time()));
    std::fs::DirBuilder::new()
        .recursive(true)
        .mode(0o700)
        .create(&dir)
        .ok()?;
    texture.save_to_png(&file).ok()?;
    Some(file.to_string_lossy().into_owned())
}
