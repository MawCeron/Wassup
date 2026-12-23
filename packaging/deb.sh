#!/bin/sh
# Repacks the RPM's files as a package for Debian 13 and Ubuntu 26.04, or
# later, and prints its path. Needs dpkg-deb. See docs/packaging.md.
#   packaging/deb.sh RPM [OUTDIR]
set -eu
rpm=$(realpath "$1")
out=$(realpath "${2:-.}")

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
chmod 755 "$work"
cd "$work"
rpm2cpio "$rpm" | cpio -idm --quiet
rm -rf usr/lib/.build-id usr/lib/systemd/user-preset usr/share/doc/wassup/README.md

# Debian has no presets for user services, so the links that enable them for
# every user come in the package.
units=usr/lib/systemd/user
mkdir -p $units/default.target.wants $units/sockets.target.wants
ln -s ../wassupd.service $units/default.target.wants/
ln -s ../wassupd.socket $units/sockets.target.wants/

mkdir -p DEBIAN usr/share/doc/wassup
cat >usr/share/doc/wassup/copyright <<'EOF'
Wassup is under the GPL, version 3 or later: see
/usr/share/common-licenses/GPL-3. The licenses of the code and the emoji
font it carries are in its About dialog and in /usr/share/licenses/wassup.
EOF

version=$(rpm -qp --qf '%{VERSION}-%{RELEASE}' "$rpm")
# The alternatives are for Ubuntu, where GTK plays video and gdk-pixbuf opens
# WebP by themselves.
cat >DEBIAN/control <<EOF
Package: wassup
Version: $version
Architecture: amd64
Maintainer: $(rpm -qp --qf '%{CHANGELOGNAME}' "$rpm" | sed 's/ - [^ ]*$//')
Installed-Size: $(du -sk usr | cut -f1)
Section: net
Priority: optional
Homepage: $(rpm -qp --qf '%{URL}' "$rpm")
Depends: libc6 (>= 2.34), libgtk-4-1 (>= 4.18), libadwaita-1-0 (>= 1.7),
 libfontconfig1, libwebp7, libwebpdemux2, libwebpmux3, glycin-loaders, bubblewrap, librsvg2-common,
 webp-pixbuf-loader | libgdk-pixbuf-2.0-0 (>= 2.44),
 libgtk-4-media-gstreamer | libgtk-4-1 (>= 4.22),
 gstreamer1.0-tools, gstreamer1.0-plugins-base, gstreamer1.0-plugins-good,
 gstreamer1.0-plugins-bad,
 dbus-user-session, util-linux
Recommends: gstreamer1.0-libav
Suggests: gnome-shell-extension-appindicator
Description: $(rpm -qp --qf '%{SUMMARY}' "$rpm")
$(rpm -qp --qf '%{DESCRIPTION}' "$rpm" | sed 's/^$/./; s/^/ /')
EOF

cat >DEBIAN/postinst <<'EOF'
#!/bin/sh
set -e
# An update restarts the daemon of whoever is logged in.
if [ "$1" = configure ] && [ -n "$2" ]; then
	deb-systemd-invoke --user daemon-reload || :
	deb-systemd-invoke --user restart wassupd.service || :
fi
EOF
cat >DEBIAN/prerm <<'EOF'
#!/bin/sh
set -e
if [ "$1" = remove ]; then
	deb-systemd-invoke --user stop wassupd.socket wassupd.service || :
fi
EOF
chmod 755 DEBIAN/postinst DEBIAN/prerm

deb=$out/wassup_${version}_amd64.deb
dpkg-deb --root-owner-group -Zxz --build . "$deb" >/dev/null
echo "$deb"
