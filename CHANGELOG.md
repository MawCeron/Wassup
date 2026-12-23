# Changelog

All notable changes to Wassup are listed here, newest first. The format
follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the
version numbers follow [Semantic Versioning](https://semver.org/).

## [Unreleased]

### Fixed

- A slow answer from the server, for a reaction, edit, deletion, sticker, GIF,
  contact, location, poll or vote, no longer holds up the other requests of the
  window, such as opening another chat. These messages also go out in the order
  they were sent, after the texts and forwards ahead of them
  ([#49](https://github.com/MawCeron/Wassup/issues/49)).

## [0.3.0] - 2026-12-23

More kinds of message, on more distributions.

### Added

- Messages from businesses that carry a template, buttons or a list, which were
  dropped before: they show their text, photo and options, and an option
  answers the business, opens a link, calls or copies a code
  ([#33](https://github.com/MawCeron/Wassup/issues/33)).
- Shared contacts and locations show their details, which were only a
  placeholder: write to a contact or copy their number, and open a location on
  OpenStreetMap or Google Maps, as chosen in the preferences. Locations show
  their map, fetched from OpenStreetMap unless turned off. Both can be sent
  from the attach menu, a location from a map link or coordinates
  ([#22](https://github.com/MawCeron/Wassup/issues/22)).
- Polls show their options and votes, which were only a placeholder, and can be
  voted in. The attach menu creates them, with one or several answers, a closing
  date, options that anyone can add, or as a quiz
  ([#21](https://github.com/MawCeron/Wassup/issues/21)).
- Mentions of everyone in a group are highlighted, and notify in a muted group
  unless the phone muted them too. They can be sent from the list that "@"
  opens, only by the admins in groups of more than 32 members
  ([#42](https://github.com/MawCeron/Wassup/issues/42)).
- Stickers with sound are shown, which were dropped before. A button over them
  plays the sound, and they keep it when forwarded, sent again or added to the
  favorites ([#41](https://github.com/MawCeron/Wassup/issues/41)).
- Making stickers with sound. From an image, with up to 10 seconds of an audio
  file, a video or a recording; or from up to 5 seconds of a video, which makes
  an animated sticker with the video's sound, another one or none. The square of
  the video to show can be moved and resized, and a long sound or video can be
  zoomed in to choose the part more precisely
  ([#41](https://github.com/MawCeron/Wassup/issues/41)).

- Packages for more distributions: a `.deb` for Debian 13 and Ubuntu 26.04, and
  a tarball of the compiled program that installs in the home, also for Arch.

### Changed

- The interface icons are redrawn with a thinner stroke and the same corners and
  sizes, and replying and forwarding have an arrow inside a chat bubble, so they
  are not mistaken for undo and redo.

### Fixed

- A chat with many animated stickers takes much less memory: only the ones on
  screen are animated, and part of the memory of a chat or a video goes back to
  the system when it is closed.
- Wassup can be linked again after removing it from the phone's linked devices,
  which failed with "invalid use of deleted device" until the daemon restarted.
  The phone also shows its right version, for devices linked from now on.
- GIFs sent from a video file go without its sound, as GIFs have none.
- Long messages and quotes use the whole width of their bubble instead of
  breaking their lines early.
- Reactions no longer cover the time of a message, nor the corner of a sticker's
  invisible bubble the name above it.

## [0.2.0] - 2026-12-01

A chat as faithful as the phone's.

### Added

- Edited and deleted messages: an edited message shows its new text marked
  as edited, and a deleted one shows a notice and loses its cached files
  ([#17](https://github.com/MawCeron/Wassup/issues/17)) ([#18](https://github.com/MawCeron/Wassup/issues/18)). The user's own messages can be edited and deleted
  from their menu, for everyone or only for the user, and the phone follows.
- Copying a message's text, and reacting with any emoji from the menu.
- Notifications for reactions to the user's messages, which respect muted
  chats ([#19](https://github.com/MawCeron/Wassup/issues/19)).
- Forwarding a message to several chats at once, with the Forwarded mark on
  forwarded messages ([#20](https://github.com/MawCeron/Wassup/issues/20)).
- Saving the file of a photo, video, document or audio to a folder, from the
  message menu.
- A waveform for voice notes, drawn as they play, shown while recording and
  sent with the note, next to the sender's picture
  ([#23](https://github.com/MawCeron/Wassup/issues/23)).
- Thumbnails for the videos Wassup sends ([#24](https://github.com/MawCeron/Wassup/issues/24)), and a player in the
  preview before sending one.
- A preview for several files at once, each with its caption, and files and
  images pasted from the clipboard as attachments.
- An image editor, in the preview of a photo and when making a sticker, to
  crop, draw and write, with undo and redo. Stickers can keep the crop square.
- Sending GIFs from a video file, and a GIF tab in the sticker picker with the
  ones the user sent. A GIF plays twice and rests on its first frame, as in
  WhatsApp Web, and loops in the viewer at twice its size.
- Channels in a view of their own ([#32](https://github.com/MawCeron/Wassup/issues/32)), with chips for chats, groups,
  channels and restricted chats, and a dot on a chip when its chats have
  unread messages.

### Changed

- Reply quotes name an attachment in the language of the interface and show
  an icon for its kind.
- The sticker picker lists recent stickers first, without a heading, and
  starts with a tile to make a new one. Stickers whose file is gone from the
  servers are left out.
- Cached files get the usual extension: `.jpg`, `.mp4` and `.ogg`, not
  `.jfif`, `.f4v` and `.oga`. Files cached by earlier versions are downloaded
  again when shown.

### Fixed

- A notification of a locked chat opens it after asking for the secret code
  ([#35](https://github.com/MawCeron/Wassup/issues/35)).
- A message of a single emoji is shown large ([#36](https://github.com/MawCeron/Wassup/issues/36)).
- GIFs that stalled on their last frame play again ([#37](https://github.com/MawCeron/Wassup/issues/37)).
- A message sent again after a failed decryption keeps its original time
  ([#39](https://github.com/MawCeron/Wassup/issues/39)).
- The sticker picker no longer crashes at the end of its list.
- A double click in the composer selects a word instead of maximizing the
  window.
- A WebP file attached as a photo is previewed and sent as one.

## [0.1.1] - 2026-11-03

### Changed

- The RPM is named `wassup-VERSION-1.x86_64.rpm`, without the Fedora release
  in it: one package serves the Fedora releases that keep the libraries it
  needs.

### Fixed

- A reply being written is no longer lost when a new message arrives in the
  same chat ([#34](https://github.com/MawCeron/Wassup/issues/34)).
- The chat on screen no longer gains an unread count from the messages that
  arrive in it ([#31](https://github.com/MawCeron/Wassup/issues/31)).
- Notifications keep working after the connection to the session bus closes
  ([#40](https://github.com/MawCeron/Wassup/issues/40)).
- When the phone's chat locks, pinned and archived chats or favorite stickers
  fail to verify on the server, Wassup asks the phone for a good copy, so
  locked chats stay locked
  ([#38](https://github.com/MawCeron/Wassup/issues/38)).
- Upgrading the package with `dnf` restarts the daemon, so the new one
  replaces the running one. When GNOME Software installs the update, log out
  and back in to start it.

## [0.1.0] - 2026-10-28

First release.

### Added

- Linking one account by QR code, as another device of the phone. Recent
  history comes with it, and older messages load on demand as you scroll up.
- Sending and receiving text, photos, videos, documents, stickers, GIFs and
  voice notes, with replies, reactions and link previews.
- Mentions: the name of a mentioned person in the text, a notification for a
  mention of the user in a muted chat, and a list of the members of a group
  when typing `@`.
- Stickers: favorites kept in sync with the phone, adding and removing a
  favorite from a chat, recent stickers, animated stickers, and new stickers
  made from images.
- Delivery and read marks, unread counts, and profile and group pictures.
- Disappearing messages, and locked chats kept behind the phone's secret
  code.
- Search for chats, and for messages inside a chat.
- A photo and video viewer inside the window, and a preview before sending a
  file.
- Notifications with the window closed, which can hide the message text,
  and a status icon with the unread count.
- Preferences, light and dark styles, a choice of chat background, and a
  Spanish translation.
- Keyboard use and screen reader support, following the GNOME guidelines.
- A daemon that runs as a systemd user service, so messages keep arriving
  with the window closed, and a UI that draws in software by default to save
  memory.
- An About dialog that lists the licenses of the code and the emoji font
  Wassup bundles.
- An RPM for Fedora, built offline from vendored dependencies.

[Unreleased]: https://github.com/MawCeron/Wassup/compare/v0.3.0...HEAD
[0.3.0]: https://github.com/MawCeron/Wassup/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/MawCeron/Wassup/compare/v0.1.1...v0.2.0
[0.1.1]: https://github.com/MawCeron/Wassup/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/MawCeron/Wassup/releases/tag/v0.1.0
