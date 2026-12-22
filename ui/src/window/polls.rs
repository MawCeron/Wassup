//! Polls: their votes in the bubble, voting, and creating them.

use super::*;
use gettextrs::{gettext, ngettext};

/// What WhatsApp allows in a poll.
const MIN_OPTIONS: usize = 2;
const MAX_OPTIONS: usize = 12;
const MAX_QUESTION: i32 = 255;
const MAX_OPTION: i32 = 100;
/// Most pictures asked for to show who voted, so a large group's poll does
/// not flood the server.
const MAX_FACES: usize = 50;

fn now_ms() -> i64 {
    glib::real_time() / 1000
}

fn is_closed(poll: &ipc::Poll, now: i64) -> bool {
    poll.end_ms > 0 && poll.end_ms <= now
}

/// Whether the user can choose or take back an option.
fn can_vote(poll: &ipc::Poll, now: i64) -> bool {
    !is_closed(poll, now) && !(poll.quiz && poll.options.iter().any(|o| o.mine))
}

fn can_add(poll: &ipc::Poll, now: i64) -> bool {
    poll.can_add && !poll.quiz && !is_closed(poll, now) && poll.options.len() < MAX_OPTIONS
}

/// The line under the question: how to answer, and until when.
fn rules(poll: &ipc::Poll, now: i64) -> String {
    let how = if is_closed(poll, now) {
        return gettext("Poll closed");
    } else if poll.quiz && !can_vote(poll, now) {
        return gettext("Quiz");
    } else if poll.quiz {
        gettext("Quiz: choose the correct answer")
    } else if poll.selectable == 1 {
        gettext("Choose one option")
    } else if poll.selectable == 0 || poll.selectable as usize >= poll.options.len() {
        gettext("Choose one or more options")
    } else {
        gettext("Choose up to {} options").replace("{}", &poll.selectable.to_string())
    };
    if poll.end_ms == 0 {
        return how;
    }
    let day = if same_day(poll.end_ms, now) {
        gettext("Today")
    } else {
        glib::DateTime::from_unix_local(poll.end_ms / 1000)
            .and_then(|d| d.format("%x"))
            .map(Into::into)
            .unwrap_or_default()
    };
    let when = format!("{day}, {}", time_of_day(poll.end_ms));
    format!("{how}\n{}", gettext("Closes: {}").replace("{}", &when))
}

/// Fills `shared`, above the time, with the question and the options, and
/// `actions`, at the end of the bubble, with the way to see who voted.
pub(super) fn show_poll(
    shared: &gtk::Box,
    actions: &gtk::Box,
    msg: &ipc::Message,
    poll: &ipc::Poll,
    owner: &Owner,
) {
    let now = now_ms();
    let card = gtk::Box::builder()
        .orientation(gtk::Orientation::Vertical)
        .spacing(4)
        .width_request(280)
        .build();
    card.append(&line(&msg.text, &["heading"]));
    card.append(&line(&rules(poll, now), &["caption", "dim-label"]));
    let most = poll.options.iter().map(|o| o.votes).max().unwrap_or(0);
    let answered = poll.options.iter().any(|o| o.correct);
    let mut first = None;
    for option in &poll.options {
        let mark = gtk::CheckButton::builder()
            .active(option.mine)
            .can_target(false)
            .can_focus(false)
            .valign(gtk::Align::Start)
            .build();
        if poll.selectable == 1 {
            // Round marks, as only one can be chosen.
            mark.set_group(first.as_ref());
            first.get_or_insert_with(|| mark.clone());
        }
        let row = option_row(option, &mark, most);
        if answered && option.correct {
            row.add_css_class("right");
        } else if answered && option.mine {
            row.add_css_class("wrong");
        }
        if can_vote(poll, now) {
            let (owner, msg, option) = (owner.clone(), msg.clone(), option.clone());
            row.connect_clicked(move |_| {
                if let Some(ui) = owner.get().and_then(std::rc::Weak::upgrade) {
                    ui.send(request::Kind::VotePoll(ipc::VotePoll {
                        account_id: msg.account_id.clone(),
                        chat_jid: msg.chat_jid.clone(),
                        message_id: msg.id.clone(),
                        option: option.name.clone(),
                        chosen: !option.mine,
                    }));
                }
            });
        } else {
            row.set_can_target(false);
            row.set_focusable(false);
        }
        card.append(&row);
    }
    if can_add(poll, now) {
        let add = gtk::Button::builder()
            .label(gettext("Add Option…"))
            .halign(gtk::Align::Start)
            .css_classes(["flat", "option-label"])
            .build();
        let (owner, msg) = (owner.clone(), msg.clone());
        add.connect_clicked(move |_| {
            if let Some(ui) = owner.get().and_then(std::rc::Weak::upgrade) {
                ui.ask_poll_option(&msg);
            }
        });
        card.append(&add);
    }
    shared.append(&card);
    if let Some(ui) = owner.get().and_then(std::rc::Weak::upgrade) {
        ui.request_faces(&msg.account_id, poll);
    }
    if most > 0 && !poll.anonymous {
        let votes = gtk::Button::builder()
            .child(
                &gtk::Label::builder()
                    .label(gettext("View Votes"))
                    .css_classes(["option-label"])
                    .build(),
            )
            .css_classes(["flat", "bubble-action"])
            .build();
        let (owner, msg) = (owner.clone(), msg.clone());
        votes.connect_clicked(move |_| {
            if let Some(ui) = owner.get().and_then(std::rc::Weak::upgrade) {
                ui.send(request::Kind::ListVotes(ipc::ListVotes {
                    account_id: msg.account_id.clone(),
                    chat_jid: msg.chat_jid.clone(),
                    message_id: msg.id.clone(),
                }));
            }
        });
        actions.append(&votes);
        actions.set_visible(true);
    }
}

/// An option: its mark, name, some of who chose it and how many, over a bar.
fn option_row(option: &ipc::PollOption, mark: &gtk::CheckButton, most: u32) -> gtk::Button {
    let name = line(&option.name, &["poll-text"]);
    name.set_hexpand(true);
    let faces = gtk::Box::builder()
        .spacing(2)
        .valign(gtk::Align::Center)
        .build();
    for person in &option.voters {
        faces.append(&face(person, 18));
    }
    let top = gtk::Box::builder().spacing(6).build();
    top.append(mark);
    top.append(&name);
    top.append(&faces);
    top.append(
        &gtk::Label::builder()
            .label(option.votes.to_string())
            .css_classes(["numeric", "caption"])
            .build(),
    );
    let content = gtk::Box::new(gtk::Orientation::Vertical, 4);
    content.append(&top);
    content.append(
        &gtk::ProgressBar::builder()
            .fraction(f64::from(option.votes) / f64::from(most.max(1)))
            .build(),
    );
    let row = gtk::Button::builder()
        .child(&content)
        .css_classes(["flat", "poll-option"])
        .build();
    let mut said = format!("{}, {}", option.name, votes_label(option.votes));
    if option.mine {
        said = format!("{said}, {}", gettext("your vote"));
    }
    if option.correct {
        said = format!("{said}, {}", gettext("correct answer"));
    }
    row.update_property(&[gtk::accessible::Property::Label(&said)]);
    row
}

fn votes_label(votes: u32) -> String {
    ngettext("{} vote", "{} votes", votes).replace("{}", &votes.to_string())
}

fn voter_name(person: &ipc::Participant) -> String {
    if person.name.is_empty() {
        user_label(&person.jid)
    } else {
        person.name.clone()
    }
}

fn face(person: &ipc::Participant, size: i32) -> adw::Avatar {
    // A number stands for a name that is not known, and has no initials.
    let named = !person.name.is_empty() && !person.name.starts_with('+');
    let avatar = adw::Avatar::new(size, Some(&voter_name(person)), named);
    if !person.avatar_path.is_empty() {
        show_avatar(&avatar, &person.avatar_path, || true);
    }
    avatar
}

/// The options written, without the empty ones, or nothing when they do not
/// make a poll. `correct` counts all the rows, and moves with them.
fn written_options(rows: &[String], correct: Option<usize>) -> Option<(Vec<String>, Option<u32>)> {
    let mut options: Vec<String> = Vec::new();
    let mut answer = None;
    for (position, row) in rows.iter().enumerate() {
        let option = row.trim();
        if option.is_empty() {
            continue;
        }
        if options.iter().any(|o| o == option) {
            return None;
        }
        if correct == Some(position) {
            answer = Some(options.len() as u32);
        }
        options.push(option.to_owned());
    }
    (options.len() >= MIN_OPTIONS && correct.is_some() == answer.is_some())
        .then_some((options, answer))
}

/// The rows of the dialog that creates a poll.
struct NewPoll {
    question: adw::EntryRow,
    list: gtk::ListBox,
    options: RefCell<Vec<(adw::EntryRow, gtk::CheckButton)>>,
    multiple: adw::SwitchRow,
    can_add: adw::SwitchRow,
    quiz: adw::SwitchRow,
    closing: adw::ExpanderRow,
    day: gtk::Calendar,
    hour: gtk::SpinButton,
    minute: gtk::SpinButton,
    hint: gtk::Label,
    send: gtk::Button,
}

impl NewPoll {
    /// Adds a row for another option; the last one is always empty, up to
    /// what a poll can have.
    fn add_row(self: &Rc<Self>) {
        let correct = gtk::CheckButton::builder()
            .valign(gtk::Align::Center)
            .visible(self.quiz.is_active())
            .tooltip_text(gettext("Correct answer"))
            .build();
        if let Some((_, first)) = self.options.borrow().first() {
            correct.set_group(Some(first));
        }
        let row = adw::EntryRow::builder()
            .title(
                gettext("Option {}").replace("{}", &(self.options.borrow().len() + 1).to_string()),
            )
            .max_length(MAX_OPTION)
            .build();
        row.add_prefix(&correct);
        self.list.append(&row);
        row.connect_changed(glib::clone!(
            #[weak(rename_to = poll)]
            self,
            move |_| {
                let full = poll
                    .options
                    .borrow()
                    .last()
                    .is_some_and(|(last, _)| !last.text().trim().is_empty());
                if full && poll.options.borrow().len() < MAX_OPTIONS {
                    poll.add_row();
                }
                poll.check();
            }
        ));
        correct.connect_toggled(glib::clone!(
            #[weak(rename_to = poll)]
            self,
            move |_| poll.check()
        ));
        self.options.borrow_mut().push((row, correct));
    }

    fn end_ms(&self) -> i64 {
        if !self.closing.enables_expansion() {
            return 0;
        }
        let day = self.day.date();
        glib::DateTime::from_local(
            day.year(),
            day.month(),
            day.day_of_month(),
            self.hour.value_as_int(),
            self.minute.value_as_int(),
            0.0,
        )
        .map_or(-1, |d| d.to_unix() * 1000)
    }

    /// The poll as written, or what it lacks.
    fn read(&self) -> Result<ipc::SendPoll, String> {
        let question = self.question.text().trim().to_owned();
        if question.is_empty() {
            return Err(gettext("Write a question and at least two options."));
        }
        let quiz = self.quiz.is_active();
        let (rows, correct): (Vec<String>, Vec<bool>) = self
            .options
            .borrow()
            .iter()
            .map(|(row, correct)| (row.text().to_string(), correct.is_active()))
            .unzip();
        let (options, _) = written_options(&rows, None)
            .ok_or_else(|| gettext("Write at least two options, all different."))?;
        let correct = if quiz {
            written_options(
                &rows,
                Some(correct.iter().position(|c| *c).unwrap_or(rows.len())),
            )
            .ok_or_else(|| gettext("Mark the correct answer."))?
            .1
        } else {
            None
        };
        let end_ms = self.end_ms();
        if end_ms != 0 && end_ms <= now_ms() {
            return Err(gettext("The closing date has passed."));
        }
        Ok(ipc::SendPoll {
            question,
            options,
            multiple: self.multiple.is_active() && !quiz,
            can_add: self.can_add.is_active() && !quiz,
            end_ms,
            correct,
            ..Default::default()
        })
    }

    fn check(&self) {
        let read = self.read();
        self.send.set_sensitive(read.is_ok());
        self.hint.set_visible(read.is_err());
        self.hint.set_label(&read.err().unwrap_or_default());
    }
}

fn two_digits(max: f64, value: f64, label: &str) -> gtk::SpinButton {
    let spin = gtk::SpinButton::with_range(0.0, max, 1.0);
    spin.set_orientation(gtk::Orientation::Vertical);
    spin.set_wrap(true);
    spin.set_width_chars(2);
    spin.set_valign(gtk::Align::Center);
    spin.connect_output(|spin| {
        spin.set_text(&format!("{:02}", spin.value_as_int()));
        glib::Propagation::Stop
    });
    spin.set_value(value);
    spin.update_property(&[gtk::accessible::Property::Label(label)]);
    spin
}

impl Window {
    /// Asks for a poll and sends it to the open chat.
    pub(super) fn ask_poll(self: &Rc<Self>) {
        let Some((account_id, chat_jid)) = self.open_ids() else {
            return;
        };
        let boxed = || {
            gtk::ListBox::builder()
                .selection_mode(gtk::SelectionMode::None)
                .css_classes(["boxed-list"])
                .build()
        };
        // Tomorrow at this time, until something else is chosen.
        let tomorrow = glib::DateTime::now_local().and_then(|d| d.add_days(1)).ok();
        let (hour, minute) = tomorrow
            .as_ref()
            .map_or((12, 0), |d| (d.hour(), d.minute()));
        let poll = Rc::new(NewPoll {
            question: adw::EntryRow::builder()
                .title(gettext("Question"))
                .max_length(MAX_QUESTION)
                .build(),
            list: boxed(),
            options: RefCell::default(),
            multiple: adw::SwitchRow::builder()
                .title(gettext("Allow Multiple Answers"))
                .build(),
            can_add: adw::SwitchRow::builder()
                .title(gettext("Allow Adding Options"))
                .subtitle(gettext("Anyone in the chat can add theirs"))
                .build(),
            quiz: adw::SwitchRow::builder()
                .title(gettext("Quiz"))
                .subtitle(gettext("One answer is correct, and it cannot be changed"))
                .build(),
            closing: adw::ExpanderRow::builder()
                .title(gettext("Closing Date"))
                .show_enable_switch(true)
                .enable_expansion(false)
                .build(),
            day: gtk::Calendar::new(),
            hour: two_digits(23.0, f64::from(hour), &gettext("Hour")),
            minute: two_digits(59.0, f64::from(minute), &gettext("Minute")),
            hint: gtk::Label::builder()
                .xalign(0.0)
                .wrap(true)
                .css_classes(["caption", "dim-label"])
                .build(),
            send: gtk::Button::builder()
                .label(gettext("Send"))
                .css_classes(["suggested-action"])
                .build(),
        });
        if tomorrow.is_some() {
            poll.day.set_date(tomorrow.as_ref());
        }
        let when = gtk::Box::builder()
            .spacing(6)
            .halign(gtk::Align::Center)
            .margin_top(6)
            .margin_bottom(6)
            .build();
        when.append(&poll.day);
        when.append(&poll.hour);
        when.append(&gtk::Label::new(Some(":")));
        when.append(&poll.minute);
        poll.closing.add_row(&when);
        let question = boxed();
        question.append(&poll.question);
        let settings = boxed();
        settings.append(&poll.multiple);
        settings.append(&poll.can_add);
        settings.append(&poll.quiz);
        settings.append(&poll.closing);
        for _ in 0..MIN_OPTIONS {
            poll.add_row();
        }
        let body = gtk::Box::builder()
            .orientation(gtk::Orientation::Vertical)
            .spacing(12)
            .margin_top(12)
            .margin_bottom(18)
            .margin_start(12)
            .margin_end(12)
            .build();
        body.append(&question);
        body.append(&poll.list);
        body.append(&poll.hint);
        body.append(&settings);
        let header = adw::HeaderBar::new();
        header.pack_end(&poll.send);
        let view = adw::ToolbarView::new();
        view.add_top_bar(&header);
        view.set_content(Some(
            &gtk::ScrolledWindow::builder()
                .hscrollbar_policy(gtk::PolicyType::Never)
                .propagate_natural_height(true)
                .child(&body)
                .build(),
        ));
        let dialog = adw::Dialog::builder()
            .title(gettext("New Poll"))
            .content_width(420)
            .child(&view)
            .build();
        let check = {
            let poll = Rc::downgrade(&poll);
            move || {
                if let Some(poll) = poll.upgrade() {
                    poll.check();
                }
            }
        };
        poll.question.connect_changed(glib::clone!(
            #[strong]
            check,
            move |_| check()
        ));
        poll.closing.connect_enable_expansion_notify(glib::clone!(
            #[strong]
            check,
            move |row| {
                row.set_expanded(row.enables_expansion());
                check();
            }
        ));
        poll.day.connect_day_selected(glib::clone!(
            #[strong]
            check,
            move |_| check()
        ));
        for spin in [&poll.hour, &poll.minute] {
            let check = check.clone();
            spin.connect_value_changed(move |_| check());
        }
        poll.quiz.connect_active_notify(glib::clone!(
            #[weak]
            poll,
            move |quiz| {
                // A quiz has one answer, and its options are the ones given.
                let on = quiz.is_active();
                poll.multiple.set_sensitive(!on);
                poll.can_add.set_sensitive(!on);
                for (_, correct) in poll.options.borrow().iter() {
                    correct.set_visible(on);
                }
                poll.check();
            }
        ));
        poll.check();
        // The handler keeps the poll for as long as the dialog has its button.
        poll.send.connect_clicked(glib::clone!(
            #[weak(rename_to = ui)]
            self,
            #[weak]
            dialog,
            #[strong]
            poll,
            move |_| {
                let Ok(written) = poll.read() else {
                    return;
                };
                dialog.close();
                ui.send(request::Kind::SendPoll(ipc::SendPoll {
                    account_id: account_id.clone(),
                    chat_jid: chat_jid.clone(),
                    ..written
                }));
            }
        ));
        dialog.present(Some(&self.window));
        poll.question.grab_focus();
    }

    /// Asks for an option to add to someone's poll.
    fn ask_poll_option(self: &Rc<Self>, msg: &ipc::Message) {
        let entry = gtk::Entry::builder()
            .max_length(MAX_OPTION)
            .activates_default(true)
            .build();
        entry.update_property(&[gtk::accessible::Property::Label(&gettext("Option"))]);
        let dialog = adw::AlertDialog::builder()
            .heading(gettext("Add Option"))
            .body(gettext(
                "Everyone in the chat will see it. It cannot be taken out.",
            ))
            .extra_child(&entry)
            .default_response("add")
            .close_response("cancel")
            .build();
        dialog.add_response("cancel", &gettext("Cancel"));
        dialog.add_response("add", &gettext("Add"));
        dialog.set_response_appearance("add", adw::ResponseAppearance::Suggested);
        dialog.set_response_enabled("add", false);
        entry.connect_changed(glib::clone!(
            #[weak]
            dialog,
            move |e| dialog.set_response_enabled("add", !e.text().trim().is_empty())
        ));
        let msg = msg.clone();
        dialog.connect_response(
            Some("add"),
            glib::clone!(
                #[weak(rename_to = ui)]
                self,
                #[weak]
                entry,
                move |_, _| {
                    ui.send(request::Kind::AddPollOption(ipc::AddPollOption {
                        account_id: msg.account_id.clone(),
                        chat_jid: msg.chat_jid.clone(),
                        message_id: msg.id.clone(),
                        option: entry.text().trim().to_owned(),
                    }));
                }
            ),
        );
        dialog.present(Some(&self.window));
        entry.grab_focus();
    }

    /// Shows the votes of a poll in the messages on screen.
    pub(super) fn poll_changed(&self, changed: &ipc::PollChanged) {
        if !self.is_current(&changed.account_id)
            || self.current_chat.borrow().as_deref() != Some(changed.chat_jid.as_str())
        {
            return;
        }
        self.change_messages(|msg| {
            let found = msg.id == changed.message_id;
            if found {
                msg.poll = changed.poll.clone();
            }
            found
        });
    }

    /// Asks for the pictures of the voters that have none here yet.
    fn request_faces(&self, account_id: &str, poll: &ipc::Poll) {
        poll.options
            .iter()
            .flat_map(|o| &o.voters)
            .filter(|v| v.avatar_path.is_empty())
            .take(MAX_FACES)
            .for_each(|v| self.request_avatar(account_id, &v.jid));
    }

    /// Shows who voted for each option.
    pub(super) fn show_votes(&self, votes: &ipc::PollVotes) {
        let mut faces = Vec::new();
        let page = adw::PreferencesPage::new();
        for option in votes.poll.iter().flat_map(|p| &p.options) {
            let group = adw::PreferencesGroup::builder()
                .title(glib::markup_escape_text(&option.name))
                .description(votes_label(option.votes))
                .build();
            for person in &option.voters {
                let row = adw::ActionRow::builder()
                    .title(voter_name(person))
                    .use_markup(false)
                    .build();
                let avatar = face(person, 32);
                faces.push((person.jid.clone(), avatar.downgrade()));
                row.add_prefix(&avatar);
                group.add(&row);
            }
            page.add(&group);
        }
        let view = adw::ToolbarView::new();
        view.add_top_bar(&adw::HeaderBar::new());
        view.set_content(Some(&page));
        adw::Dialog::builder()
            .title(&votes.question)
            .content_width(400)
            .content_height(480)
            .child(&view)
            .build()
            .present(Some(&self.window));
        self.vote_faces.replace(faces);
        if let (Some(account), Some(poll)) = (self.account.borrow().as_ref(), &votes.poll) {
            self.request_faces(&account.id, poll);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn poll(selectable: u32) -> ipc::Poll {
        ipc::Poll {
            options: vec![ipc::PollOption::default(), ipc::PollOption::default()],
            selectable,
            ..Default::default()
        }
    }

    #[test]
    fn closed_polls_and_answered_quizzes_take_no_votes() {
        let mut p = poll(1);
        assert!(can_vote(&p, 10) && !can_add(&p, 10));
        p.can_add = true;
        p.end_ms = 11;
        assert!(can_vote(&p, 10) && can_add(&p, 10));
        assert!(!can_vote(&p, 11) && !can_add(&p, 11));
        p.end_ms = 0;
        p.options[0].mine = true;
        assert!(can_vote(&p, 10)); // A vote can change,
        p.quiz = true;
        assert!(!can_vote(&p, 10)); // but not an answer.
        let mut full = poll(1);
        full.can_add = true;
        full.options = vec![ipc::PollOption::default(); MAX_OPTIONS];
        assert!(!can_add(&full, 10));
    }

    #[test]
    fn only_complete_options_make_a_poll() {
        let rows = |list: &[&str]| list.iter().map(|s| s.to_string()).collect::<Vec<_>>();
        assert_eq!(
            written_options(&rows(&["", " a ", "b", ""]), Some(2)),
            Some((rows(&["a", "b"]), Some(1)))
        );
        assert_eq!(
            written_options(&rows(&["a", "b"]), None),
            Some((rows(&["a", "b"]), None))
        );
        assert_eq!(written_options(&rows(&["a", ""]), None), None);
        assert_eq!(written_options(&rows(&["a", "a "]), None), None);
        // The correct answer is an empty row, or none.
        assert_eq!(written_options(&rows(&["a", "b", ""]), Some(2)), None);
        assert_eq!(written_options(&rows(&["a", "b"]), Some(2)), None);
    }
}
