//! The bar that gives a sticker its sound: from a file or the microphone, cut
//! to the part wanted.

use std::path::PathBuf;
use std::time::Duration;

use super::*;
use gettextrs::gettext;

pub(super) struct SoundBar {
    /// The bar: one page to add a sound, another while recording, and another
    /// with the sound.
    pub(super) stack: gtk::Stack,
    /// Why the last sound could not be added.
    problem: gtk::Label,
    recorded: gtk::Label,
    play: gtk::Button,
    trim: Rc<Trim>,
    /// Shown instead of the part when the sound is the video's, cut with it.
    with_video: gtk::Label,
    length: gtk::Label,
    /// Longest sound, in seconds.
    longest: Cell<f64>,
    /// The sound of the video the sticker is made from, the part of the video
    /// chosen, and what starts that part over.
    video: RefCell<Option<Video>>,
    use_video: gtk::Button,
    uses_video: Cell<bool>,
    sound: RefCell<Option<Rc<Sound>>>,
    recording: RefCell<Option<gio::Subprocess>>,
    player: RefCell<Option<gtk::MediaFile>>,
}

type Video = (Rc<Sound>, Rc<Trim>, Rc<dyn Fn()>);

impl SoundBar {
    pub(super) fn new(longest: f64) -> Rc<Self> {
        let row = || {
            gtk::Box::builder()
                .spacing(8)
                .margin_top(8)
                .margin_bottom(8)
                .margin_start(12)
                .margin_end(12)
                .build()
        };
        let file = gtk::Button::builder()
            .child(
                &adw::ButtonContent::builder()
                    .icon_name("wassup-waveform-symbolic")
                    .label(gettext("Add Sound…"))
                    .build(),
            )
            .build();
        let record = gtk::Button::builder()
            .child(
                &adw::ButtonContent::builder()
                    .icon_name("wassup-voice-note-symbolic")
                    .label(gettext("Record"))
                    .build(),
            )
            .build();
        let problem = gtk::Label::builder()
            .css_classes(["error"])
            .wrap(true)
            .visible(false)
            .build();
        let use_video = gtk::Button::builder()
            .label(gettext("Use the Video's Sound"))
            .visible(false)
            .build();
        let add = row();
        add.set_halign(gtk::Align::Center);
        add.append(&use_video);
        add.append(&file);
        add.append(&record);
        add.append(&problem);

        let recorded = gtk::Label::builder().css_classes(["numeric"]).build();
        let stop = gtk::Button::builder()
            .label(gettext("Stop"))
            .css_classes(["suggested-action"])
            .build();
        let recording = row();
        recording.set_halign(gtk::Align::Center);
        recording.append(
            &gtk::Label::builder()
                .label("●")
                .css_classes(["recording-dot"])
                .build(),
        );
        recording.append(&recorded);
        recording.append(&stop);

        let play = gtk::Button::builder()
            .valign(gtk::Align::Center)
            .css_classes(["circular"])
            .build();
        let trim = Trim::new();
        let length = gtk::Label::builder()
            .css_classes(["numeric"])
            .width_chars(6)
            .build();
        let remove = gtk::Button::builder()
            .icon_name("wassup-delete-symbolic")
            .tooltip_text(gettext("Remove the Sound"))
            .valign(gtk::Align::Center)
            .css_classes(["circular", "flat"])
            .build();
        let chosen = row();
        chosen.append(&play);
        let with_video = gtk::Label::builder()
            .label(gettext("The video's sound"))
            .xalign(0.0)
            .hexpand(true)
            .visible(false)
            .build();
        chosen.append(&with_video);
        chosen.append(&trim.widget);
        chosen.append(&length);
        chosen.append(&remove);

        let stack = gtk::Stack::new();
        stack.add_named(&add, Some("add"));
        stack.add_named(&recording, Some("recording"));
        stack.add_named(&chosen, Some("sound"));
        let this = Rc::new(Self {
            stack,
            problem,
            recorded,
            play,
            trim,
            with_video,
            length,
            longest: Cell::new(longest),
            video: RefCell::default(),
            use_video,
            uses_video: Cell::new(false),
            sound: RefCell::default(),
            recording: RefCell::default(),
            player: RefCell::default(),
        });
        show_sound(&this.play, false);
        this.use_video.connect_clicked(glib::clone!(
            #[weak]
            this,
            move |_| this.take_video()
        ));
        file.connect_clicked(glib::clone!(
            #[weak]
            this,
            move |_| this.choose_file()
        ));
        record.connect_clicked(glib::clone!(
            #[weak]
            this,
            move |_| this.record()
        ));
        stop.connect_clicked(glib::clone!(
            #[weak]
            this,
            move |_| this.stop_recording()
        ));
        remove.connect_clicked(glib::clone!(
            #[weak]
            this,
            move |_| {
                this.stop();
                this.fail("");
            }
        ));
        this.play.connect_clicked(glib::clone!(
            #[weak]
            this,
            move |_| this.toggle()
        ));
        this.trim.connect_changed(glib::clone!(
            #[weak]
            this,
            move || {
                this.stop();
                this.show_length();
            }
        ));
        this
    }

    /// Lets a button be pressed only while no sound is being recorded or read.
    pub(super) fn hold(self: &Rc<Self>, button: &gtk::Button) {
        let update = glib::clone!(
            #[weak]
            button,
            move |stack: &gtk::Stack| {
                let recording = stack.visible_child_name().as_deref() == Some("recording");
                button.set_sensitive(!recording && stack.get_sensitive());
            }
        );
        self.stack.connect_visible_child_name_notify(update.clone());
        self.stack.connect_sensitive_notify(update);
    }

    /// The sound to send, encoded, with its waveform; none if there is none.
    pub(super) async fn encoded(&self) -> Result<Option<(PathBuf, Vec<u8>)>, String> {
        let Some(sound) = self.sound.borrow().clone() else {
            return Ok(None);
        };
        let (from, to) = self.part();
        let file = sound.encode(from, to).await?;
        Ok(Some((file, sound.bars(from, to))))
    }

    /// The part of the sound chosen, from and to, in seconds.
    fn part(&self) -> (f64, f64) {
        let video = self.video.borrow();
        match video.as_ref().filter(|_| self.uses_video.get()) {
            Some((sound, cut, _)) => {
                let (from, to) = cut.part();
                (from.min(sound.seconds), to.min(sound.seconds))
            }
            None => self.trim.part(),
        }
    }

    /// Reads the sound of the video the sticker is made from, and uses it until
    /// another is chosen. `restart` starts the part of the video over.
    pub(super) async fn offer_video(
        &self,
        path: &std::path::Path,
        cut: Rc<Trim>,
        restart: impl Fn() + 'static,
    ) {
        self.stack.set_sensitive(false);
        // A video without sound is no problem: it just does not offer it.
        if let Ok(sound) = Sound::from_file(path).await {
            let sound = Rc::new(sound);
            cut.set_sound(sound.clone());
            self.video.replace(Some((sound, cut, Rc::new(restart))));
            self.use_video.set_visible(true);
            self.take_video();
        }
        self.stack.set_sensitive(true);
    }

    fn take_video(&self) {
        if let Some((sound, ..)) = self.video.borrow().as_ref() {
            self.sound.replace(Some(sound.clone()));
            self.show_chosen(true);
        }
    }

    fn show_chosen(&self, uses_video: bool) {
        self.uses_video.set(uses_video);
        self.with_video.set_visible(uses_video);
        self.trim.widget.set_visible(!uses_video);
        self.length.set_visible(!uses_video);
        self.show_problem("");
        self.stack.set_visible_child_name("sound");
    }

    /// The video was cut again, to this many seconds: no sound outlasts it.
    pub(super) fn video_cut(&self, seconds: f64) {
        self.longest.set(seconds);
        self.trim.limit(seconds);
        if self.uses_video.get() {
            self.stop();
        }
    }

    /// Stops playing and recording.
    pub(super) fn stop(&self) {
        self.stop_recording();
        if let Some(media) = self.player.take() {
            media.pause();
            media.clear();
        }
        self.trim.set_playing(None);
        show_sound(&self.play, false);
    }

    fn show_length(&self) {
        self.length.set_label(&seconds_text(self.trim.part()));
    }

    /// Says that the sound can't be used, and offers to add another.
    pub(super) fn fail(&self, problem: &str) {
        self.sound.take();
        self.uses_video.set(false);
        self.show_problem(problem);
        self.stack.set_visible_child_name("add");
    }

    pub(super) fn show_problem(&self, problem: &str) {
        self.problem.set_label(problem);
        self.problem.set_visible(!problem.is_empty());
    }

    fn take(&self, sound: Result<Sound, String>) {
        match sound {
            Ok(sound) => {
                let sound = Rc::new(sound);
                self.trim
                    .reset(sound.seconds, self.longest.get(), Some(sound.clone()));
                self.sound.replace(Some(sound));
                self.show_length();
                self.show_chosen(false);
            }
            Err(e) => self.fail(&e),
        }
    }

    fn choose_file(self: &Rc<Self>) {
        let filter = gtk::FileFilter::new();
        filter.set_name(Some(&gettext("Audio and Videos")));
        filter.add_mime_type("audio/*");
        filter.add_mime_type("video/*");
        let filters = gio::ListStore::new::<gtk::FileFilter>();
        filters.append(&filter);
        let dialog = gtk::FileDialog::builder()
            .title(gettext("Add Sound"))
            .modal(true)
            .filters(&filters)
            .build();
        let window = self.stack.root().and_downcast::<gtk::Window>();
        let this = Rc::downgrade(self);
        glib::spawn_future_local(async move {
            let file = dialog.open_future(window.as_ref()).await;
            let Some(path) = file.ok().and_then(|f| f.path()) else {
                return;
            };
            if let Some(this) = this.upgrade() {
                this.stack.set_sensitive(false);
                this.take(Sound::from_file(&path).await);
                this.stack.set_sensitive(true);
            }
        });
    }

    fn record(self: &Rc<Self>) {
        self.show_problem("");
        let (process, raw) = match record() {
            Ok(started) => started,
            Err(e) => return self.show_problem(&e),
        };
        self.recording.replace(Some(process.clone()));
        self.stack.set_visible_child_name("recording");
        let (started, longest) = (std::time::Instant::now(), self.longest.get());
        let this = Rc::downgrade(self);
        let tick = move || {
            let Some(this) = this.upgrade() else {
                return glib::ControlFlow::Break;
            };
            if this.recording.borrow().is_none() {
                return glib::ControlFlow::Break;
            }
            let elapsed = started.elapsed().as_secs_f64();
            this.recorded.set_label(&format!(
                "{} / {}",
                clock(elapsed.min(longest)),
                clock(longest)
            ));
            if elapsed >= longest {
                this.stop_recording();
            }
            glib::ControlFlow::Continue
        };
        tick();
        glib::timeout_add_local(Duration::from_millis(100), tick);
        // Ends when stopped, or early if there is no microphone.
        let this = Rc::downgrade(self);
        glib::spawn_future_local(async move {
            let _ = process.wait_future().await;
            let sound = Sound::from_raw(raw).await;
            if let Some(this) = this.upgrade() {
                this.recording.take();
                this.take(sound.map_err(|_| gettext("Couldn't record. Is there a microphone?")));
            }
        });
    }

    fn stop_recording(&self) {
        if let Some(process) = self.recording.take() {
            // SIGINT lets it write what it still holds.
            process.send_signal(2);
            glib::timeout_add_local_once(Duration::from_secs(3), move || {
                if !process.has_exited() && !process.has_signaled() {
                    process.force_exit();
                }
            });
        }
    }

    fn toggle(self: &Rc<Self>) {
        if self.player.borrow().is_some() {
            return self.stop();
        }
        let this = self.clone();
        glib::spawn_future_local(async move {
            let part = this.part();
            let file = match this.encoded().await {
                Ok(Some((file, _))) => file,
                Ok(None) => return,
                Err(e) => return this.fail(&e),
            };
            // It may have been cut again, played or removed meanwhile.
            let stale = part != this.part()
                || this.player.borrow().is_some()
                || this.sound.borrow().is_none();
            if stale {
                std::fs::remove_file(file).ok();
                return;
            }
            let media = gtk::MediaFile::for_filename(&file);
            media.connect_timestamp_notify(glib::clone!(
                #[weak]
                this,
                move |media| {
                    if this.player.borrow().as_ref() == Some(media) {
                        this.trim
                            .set_playing(Some(part.0 + media.timestamp() as f64 / 1e6));
                    }
                }
            ));
            media.connect_ended_notify(glib::clone!(
                #[weak]
                this,
                move |media| {
                    if media.is_ended() {
                        this.stop();
                    }
                }
            ));
            // Open from the start, so its name is not needed any more.
            media.connect_prepared_notify(move |_| {
                std::fs::remove_file(&file).ok();
            });
            media.play();
            if let Some((.., restart)) = this.video.borrow().as_ref()
                && this.uses_video.get()
            {
                restart();
            }
            this.player.replace(Some(media));
            show_sound(&this.play, true);
        });
    }
}
