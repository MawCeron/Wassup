<div align="center">

<img src="data/brand/wassup-lockup.svg" alt="Wassup" height="96">

An unofficial, native WhatsApp client for GNOME. No web view, so it stays
light on memory: about 97 MB with an ordinary chat open, daemon and UI together.

[Website](https://mawceron.dev/wassup)

[![Release](https://img.shields.io/github/v/release/MawCeron/Wassup?style=for-the-badge)](https://github.com/MawCeron/Wassup/releases/latest)
[![Build](https://img.shields.io/github/actions/workflow/status/MawCeron/Wassup/ci.yml?style=for-the-badge)](https://github.com/MawCeron/Wassup/actions)
[![License](https://img.shields.io/github/license/MawCeron/Wassup?style=for-the-badge)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?style=for-the-badge&logo=go&logoColor=white)](https://go.dev)
[![Rust](https://img.shields.io/badge/Rust-2024-000000?style=for-the-badge&logo=rust&logoColor=white)](https://www.rust-lang.org)

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="data/screenshots/chat-dark.png">
  <img src="data/screenshots/chat-light.png" alt="A group chat in Wassup with a link preview, a voice note with its waveform, a forwarded message, an edited reply and a poll" width="100%">
</picture>

</div>

> [!CAUTION]
> Since this is an unofficial client, Meta could restrict accounts that use it. Try it with a secondary number first.

---

## About

Wassup speaks the WhatsApp protocol natively instead of wrapping WhatsApp Web,
so it uses about 97 MB with an ordinary chat open, where the clients built on a
web view use over 1 GB. It links to your phone as another device, shows your chats in
a GTK 4 and libadwaita window, and keeps receiving messages and notifying you
after you close that window.

It supports one account.

### Built with

[![whatsmeow](https://img.shields.io/badge/whatsmeow-gray?style=for-the-badge)](https://github.com/tulir/whatsmeow)
[![GTK 4](https://img.shields.io/badge/GTK%204-gray?style=for-the-badge&logo=gtk&logoColor=white)](https://www.gtk.org)
[![libadwaita](https://img.shields.io/badge/libadwaita-gray?style=for-the-badge)](https://gnome.pages.gitlab.gnome.org/libadwaita/)
[![SQLite](https://img.shields.io/badge/SQLite-gray?style=for-the-badge&logo=sqlite&logoColor=white)](https://www.sqlite.org)

---

## Features

- Links your account by QR code, as another device of your phone, and brings in
  your recent history; older messages load as you scroll up
- Sends and receives text, photos, videos, documents, stickers, GIFs and voice
  notes, with replies, reactions, link previews and mentions
- Creates polls and votes in them, sends contacts and locations with their map,
  and shows and answers the messages of businesses
- Shows edited and deleted messages, and edits, deletes, copies and forwards
  messages from their menu
- Crops, draws on and writes on a photo before sending it, or before making a
  sticker from it; pasted files and images are attached
- Typing `@` in a group lists its members; a mention of you notifies even in a
  muted chat
- Plays animated stickers, stickers with sound and GIFs, makes stickers from an
  image or a video, and keeps your favorite stickers in sync with the phone
- Shows delivery and read marks, unread counts, and profile and group pictures
- Keeps disappearing messages and locked chats as the phone does
- Searches chats, and messages inside a chat
- Notifies through the desktop even with the window closed, can hide the
  message text, and shows the unread count as a status icon
- Follows the GNOME guidelines, works with the keyboard and screen readers, and
  is translated (Spanish so far)
- Light and dark styles, and a choice of chat background

---

## Installation

> [!NOTE]
> Early development. Wassup is used daily on Fedora 45. On Debian 13, Ubuntu
> 26.04 and Arch only its window has been tested, in containers: notifications
> and starting at login have not.

Every package is on the [latest release](https://github.com/MawCeron/Wassup/releases/latest),
for x86_64 computers with systemd.

### Fedora 44 and 45

```bash
sudo dnf install ./wassup-*.x86_64.rpm
```

### Debian 13 and Ubuntu 26.04, or later

```bash
sudo apt install ./wassup_*_amd64.deb
```

### Arch, or without root

Unpack `wassup-*-linux-x86_64.tar.xz` and follow its `README.md`: install what
Wassup needs, then run `./install.sh`, which installs it in your home. The same
script from a newer tarball updates it, and `./install.sh --uninstall` removes it
and keeps your data.

### After installing

Open Wassup from the application launcher and scan the QR code with your
phone, as when linking any other device.

Updating with `dnf` or `apt` restarts the daemon. If GNOME Software installs the
update, log out and back in to start the new one.

### From source

Build the daemon and the UI as described in
[`docs/development.md`](docs/development.md), or the packages as described in
[`docs/packaging.md`](docs/packaging.md).

---

## Usage

```bash
wassup               # opens the window; the daemon starts on its own
wassup --toggle      # shows the window, or closes it if it has focus
```

On Wayland, bind `wassup --toggle` to a key in Settings, Keyboard, Custom
Shortcuts.

Closing the window leaves the daemon running, so notifications keep arriving.
`Ctrl+Q` quits after confirming and stops both until you open Wassup again.

---

## Keyboard shortcuts

`Ctrl+?` lists them in the app.

| Shortcut | Action |
|---|---|
| `Ctrl+F` | Search chats |
| `Ctrl+Shift+F` | Search messages inside the open chat |
| `Ctrl+,` | Preferences |
| `Ctrl+?` | Keyboard shortcuts |
| `Ctrl+W` | Close the window, leaving the daemon notifying |
| `Ctrl+Q` | Quit, after confirming, and stop the daemon |

---

## Troubleshooting

**The window says it can't reach the Wassup service.** Start the daemon with
`systemctl --user start wassupd.socket`. Its log is in
`journalctl --user -u wassupd`.

**A notification never arrives.** Check that the daemon is running with
`systemctl --user status wassupd`, and that the window was closed with `Ctrl+W`
or the close button, not quit with `Ctrl+Q`.

---

## What it connects to

Wassup talks to WhatsApp's servers. It also visits the pages of the links you
send, for their preview, and asks OpenStreetMap for the map of a location on
screen. Both can be turned off in the preferences.

---

## Memory

With a real account of about 11,000 messages and an ordinary chat open, the
daemon and the UI together use about 97 MB (PSS). A chat full of animated
stickers with sound is an extreme case. On the same account and in the same
chats, in one session with each:

| | Wassup 0.3.0 | Karere 4.7.1, on WhatsApp Web |
|---|---|---|
| A chat with few stickers | 97 MB | 1,269 MB |
| A chat full of animated stickers with sound | 133 MB | 1,378 MB |
| Back in the first chat, some 3 minutes later | 118 MB | 1,367 MB |

An earlier session with Wassup went from 99 MB to 189 MB in the chat full of
stickers, as it depends on what is seen and played. Emoji are drawn with a bitmap font that the package carries,
because the default emoji font makes the UI grow by hundreds of megabytes once
emoji are shown. Method, caveats and every figure are in
[`docs/performance.md`](docs/performance.md).

Beyond that, memory depends mostly on the media in your chats, not on Wassup
itself. A photo, a video or an animated sticker has to be decoded to be shown,
in this or any other client, and takes far more memory then than its file does
on disk. A chat with many of them open will use more than one with only text.
Wassup keeps that to a minimum: only the stickers on screen are animated, and
part of the memory goes back to the system when you change chats.

---

## How it works

Two processes talk over a Unix socket with Protocol Buffers:

- **`daemon/`**, in Go, uses [whatsmeow](https://github.com/tulir/whatsmeow)
  for the protocol and SQLite for storage. It runs as a systemd user service,
  so it keeps receiving messages when the UI is closed.
- **`ui/`**, in Rust, is a GTK 4 and libadwaita window that draws in software
  by default to save memory.

---

## Project structure

```
Wassup/
├── .github/
│   └── workflows/     CI on Fedora and Debian, plus the release build
├── daemon/            The Go daemon: protocol, storage, notifications
├── data/              Icons, brand, screenshots, licenses and AppStream metadata
├── docs/              Development, packaging, IPC, performance and roadmap
├── packaging/         The RPM spec, the .deb, the tarball and the systemd units
├── po/                Translations
├── proto/             ipc.proto, the schema between the daemon and the UI
├── ui/                The Rust GTK 4 interface
├── CHANGELOG.md
├── CONTRIBUTING.md
└── LICENSE
```

---

## Roadmap

| Release | Focus |
|---------|-------|
| 0.4.0 | Managing chats: muted marks, archiving, muting, pinning and deleting |
| 0.5.0 | Accounts and access: several accounts, linking by phone number, an application lock |

See [`docs/roadmap.md`](docs/roadmap.md) for what is done and what each
release holds, or the
[milestones](https://github.com/MawCeron/Wassup/milestones) for progress.

---

## Documentation

| Resource | What it covers |
|----------|----------------|
| [CHANGELOG.md](CHANGELOG.md) | What changed in each release |
| [docs/roadmap.md](docs/roadmap.md) | What is done and what comes next |
| [docs/development.md](docs/development.md) | Setup, configuration and how media works |
| [docs/packaging.md](docs/packaging.md) | Building the packages and publishing a release |
| [docs/translating.md](docs/translating.md) | Adding or updating a translation |
| [docs/ipc.md](docs/ipc.md) | The protocol between the daemon and the UI |
| [docs/performance.md](docs/performance.md) | Memory measurements |
| [docs/visual-identity.md](docs/visual-identity.md) | Icons and look |

---

## Contributing

Pull requests are welcome; see [CONTRIBUTING.md](CONTRIBUTING.md). For anything
larger than a fix, open an issue before writing code.

---

## License

Distributed under the GPL-3.0-or-later license. See [LICENSE](LICENSE) for more
information. The licenses of the code Wassup bundles are in its About dialog.
