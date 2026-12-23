# Wassup

Wassup is an unofficial WhatsApp client for Linux. This is the compiled
program, for Debian 13, Ubuntu 26.04 and Arch, or later. On Fedora, use the
RPM. Both are at <https://github.com/MawCeron/Wassup/releases>.

## Install

1. Install what Wassup needs.

   Debian:

   ```sh
   sudo apt install libadwaita-1-0 libwebp7 libwebpdemux2 libwebpmux3 glycin-loaders bubblewrap librsvg2-common gstreamer1.0-tools gstreamer1.0-plugins-base gstreamer1.0-plugins-good gstreamer1.0-plugins-bad gstreamer1.0-libav libgtk-4-media-gstreamer webp-pixbuf-loader
   ```

   Ubuntu:

   ```sh
   sudo apt install libadwaita-1-0 libwebp7 libwebpdemux2 libwebpmux3 glycin-loaders bubblewrap librsvg2-common gstreamer1.0-tools gstreamer1.0-plugins-base gstreamer1.0-plugins-good gstreamer1.0-plugins-bad gstreamer1.0-libav
   ```

   Arch:

   ```sh
   sudo pacman -S --needed libadwaita libwebp glycin bubblewrap librsvg gst-plugins-base gst-plugins-good gst-plugins-bad gst-libav
   ```

2. Install Wassup in your home. It does not need `sudo`.

   ```sh
   ./install.sh
   ```

3. Open Wassup from the application launcher and scan the QR code with your
   phone.

To update, run `./install.sh` from a newer tarball.

## Remove

```sh
./install.sh --uninstall
```

Your account, messages and settings stay. The script says where they are.
