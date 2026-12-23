# Go binaries carry no debug data Fedora's tools can split out.
%global debug_package %{nil}
# The emoji font, built by https://github.com/MawCeron/twemoji-cbdt.
%global font_version 17.0.3.1

Name:           wassup
Version:        0.3.0
# No dist tag: one package for every Fedora release whose libraries it needs.
Release:        1
Summary:        Unofficial WhatsApp client for GNOME

License:        GPL-3.0-or-later
URL:            https://github.com/MawCeron/Wassup
Source0:        %{name}-%{version}.tar.gz
Source1:        %{name}-%{version}-vendor.tar.xz
# The font and its license, which packaging/tarballs.sh downloads.
Source2:        TwemojiCBDT-%{font_version}.ttf
Source3:        twemoji-cbdt-NOTICE
Source4:        twemoji-cbdt-LICENSE-GRAPHICS

ExclusiveArch:  x86_64 aarch64

BuildRequires:  golang >= 1.26.9
BuildRequires:  cargo
BuildRequires:  rust >= 1.92
BuildRequires:  pkgconfig(gtk4) >= 4.18
BuildRequires:  pkgconfig(libadwaita-1) >= 1.7
BuildRequires:  pkgconfig(libwebp)
BuildRequires:  pkgconfig(fontconfig)
BuildRequires:  glib2-devel
BuildRequires:  protobuf-compiler
BuildRequires:  gettext
BuildRequires:  desktop-file-utils
BuildRequires:  appstream
BuildRequires:  systemd-rpm-macros

# Images and stickers are decoded by glycin; video, audio and voice
# notes go through GStreamer.
Requires:       glycin-loaders
Requires:       gstreamer1
Requires:       gstreamer1-plugins-base
Requires:       gstreamer1-plugins-good
# Its parsers read the videos that GIFs and stickers are made from.
Requires:       gstreamer1-plugins-bad-free
# setpriv keeps a recording from outliving the window.
Requires:       util-linux
Recommends:     gstreamer1-plugin-openh264
# GNOME shows the status icon only with this extension.
Suggests:       gnome-shell-extension-appindicator

%description
Wassup is a WhatsApp client for GNOME that speaks the protocol natively,
without a web view, and stays light on memory. A background service keeps
notifications coming while the window is closed.

Wassup is not affiliated with, endorsed by or connected to WhatsApp or Meta.

%prep
%autosetup -n %{name}-%{version}
tar -xJf %{SOURCE1}
cp -p %{SOURCE3} NOTICE-twemoji-cbdt
cp -p %{SOURCE4} LICENSE-twemoji-cbdt-graphics

%build
(cd daemon && GOFLAGS=-mod=vendor go build -trimpath -ldflags "-B gobuildid" -o wassupd .)
(cd ui && cargo build --release --offline --locked)

%install
install -Dm0755 daemon/wassupd %{buildroot}%{_bindir}/wassupd
install -Dm0755 ui/target/release/wassup %{buildroot}%{_bindir}/wassup
install -Dm0644 packaging/wassupd.service %{buildroot}%{_userunitdir}/wassupd.service
install -Dm0644 packaging/wassupd.socket %{buildroot}%{_userunitdir}/wassupd.socket
install -Dm0644 packaging/80-wassup.preset %{buildroot}%{_userpresetdir}/80-wassup.preset
install -Dm0644 packaging/io.github.MawCeron.Wassup.service \
    %{buildroot}%{_datadir}/dbus-1/services/io.github.MawCeron.Wassup.service
msgfmt --desktop -d po --template packaging/io.github.MawCeron.Wassup.desktop \
    -o io.github.MawCeron.Wassup.desktop
desktop-file-install --dir=%{buildroot}%{_datadir}/applications io.github.MawCeron.Wassup.desktop
install -Dm0644 data/io.github.MawCeron.Wassup.metainfo.xml \
    %{buildroot}%{_metainfodir}/io.github.MawCeron.Wassup.metainfo.xml
install -Dm0644 data/icons/hicolor/scalable/apps/io.github.MawCeron.Wassup.svg \
    %{buildroot}%{_datadir}/icons/hicolor/scalable/apps/io.github.MawCeron.Wassup.svg
install -Dm0644 data/icons/hicolor/symbolic/apps/io.github.MawCeron.Wassup-symbolic.svg \
    %{buildroot}%{_datadir}/icons/hicolor/symbolic/apps/io.github.MawCeron.Wassup-symbolic.svg
install -Dm0644 %{SOURCE2} %{buildroot}%{_datadir}/wassup/fonts/TwemojiCBDT.ttf
po/i18n.sh install %{buildroot}%{_datadir}/locale
%find_lang %{name}

%check
desktop-file-validate %{buildroot}%{_datadir}/applications/io.github.MawCeron.Wassup.desktop
appstreamcli validate --no-net %{buildroot}%{_metainfodir}/io.github.MawCeron.Wassup.metainfo.xml
(cd daemon && GOFLAGS=-mod=vendor go test ./...)
(cd ui && cargo test --release --offline --locked)

%post
%systemd_user_post wassupd.socket wassupd.service
# An upgrade runs the old package's postun, and 0.1.0 had no restart in it, so
# the new package marks the restart too. Drop this once 0.1.0 is long gone.
if [ $1 -ge 2 ] && [ -x /usr/lib/systemd/systemd-update-helper ]; then
    /usr/lib/systemd/systemd-update-helper mark-restart-user-units wassupd.service || :
fi

%preun
%systemd_user_preun wassupd.socket wassupd.service

%postun
%systemd_user_postun_with_restart wassupd.service

%files -f %{name}.lang
%license LICENSE NOTICE-twemoji-cbdt LICENSE-twemoji-cbdt-graphics
%doc README.md
%{_bindir}/wassup
%{_bindir}/wassupd
%{_userunitdir}/wassupd.service
%{_userunitdir}/wassupd.socket
%{_userpresetdir}/80-wassup.preset
%{_datadir}/dbus-1/services/io.github.MawCeron.Wassup.service
%{_datadir}/applications/io.github.MawCeron.Wassup.desktop
%{_metainfodir}/io.github.MawCeron.Wassup.metainfo.xml
%{_datadir}/icons/hicolor/scalable/apps/io.github.MawCeron.Wassup.svg
%{_datadir}/icons/hicolor/symbolic/apps/io.github.MawCeron.Wassup-symbolic.svg
%{_datadir}/wassup

%changelog
* Wed Dec 23 2026 Mauricio Cerón Medina <ceron.maw@gmail.com> - 0.3.0-1
- Show the messages of businesses with templates, buttons and lists, and answer them
- Show and send contacts and locations, with their map
- Show, vote in and create polls
- Mention everyone in a group, and highlight and notify those mentions
- Play stickers with sound, and make them from an image or a video
- Redraw the interface icons
- Send GIFs without the sound of their video
- Require the GStreamer parsers that GIFs and stickers from a video need
* Tue Dec 01 2026 Mauricio Cerón Medina <ceron.maw@gmail.com> - 0.2.0-1
- Show edited and deleted messages, and edit, delete, copy and forward messages from their menu
- Notify about reactions, and react with any emoji
- Draw the waveform of voice notes, show it while recording, and send it
- Send videos with a thumbnail, and play them in the preview before sending
- Preview several files at once, paste files and images as attachments, and edit images before sending them or making a sticker
- Send GIFs, with a GIF tab in the sticker picker, and play them twice as WhatsApp Web does
- Download a message's file to a folder
- Show channels apart from chats, and mark the kinds of chat that have unread messages
- Fix GIFs that stall, a crash in the sticker picker, and a double click in the composer maximizing the window
* Tue Nov 03 2026 Mauricio Cerón Medina <ceron.maw@gmail.com> - 0.1.1-1
- Keep a reply being written when a new message arrives in the chat
- Mark the open chat read while it is on screen
- Keep notifications working after the session bus connection closes
- Recover chat locks and favorite stickers when their sync fails to verify
- Restart the daemon when the package is upgraded with dnf
- Name the RPM without a Fedora release
* Wed Oct 28 2026 Mauricio Cerón Medina <ceron.maw@gmail.com> - 0.1.0-1
- First release
