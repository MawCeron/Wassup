#!/bin/sh
# Installs Wassup in your home, without root, or updates it.
#   ./install.sh
#   ./install.sh --uninstall    removes the program and keeps your data
set -eu
here=$(cd "$(dirname "$0")" && pwd)
bin=$HOME/.local/bin
data=${XDG_DATA_HOME:-$HOME/.local/share}
config=${XDG_CONFIG_HOME:-$HOME/.config}
units=$config/systemd/user
manifest=$data/wassup/install-manifest

fail() {
	printf '%s\n' "$@" >&2
	exit 1
}

# Deletes the files listed in standard input, and the directories left empty.
remove() {
	while IFS= read -r file; do
		rm -f -- "$file"
		rmdir -p --ignore-fail-on-non-empty -- "$(dirname "$file")" 2>/dev/null || :
	done
}

[ "$(id -u)" != 0 ] || fail "Run this script without sudo: Wassup installs in your home."

case "${1:-}" in
"") ;;
--uninstall)
	[ -f "$manifest" ] || fail "Wassup is not installed here."
	systemctl --user disable --now wassupd.socket wassupd.service || :
	remove <"$manifest"
	echo "$manifest" | remove
	systemctl --user daemon-reload || :
	echo "Wassup is removed. Your account, messages and settings are still in:"
	echo "  $data/wassup"
	echo "  $config/wassup"
	exit
	;;
*) fail "Usage: ./install.sh [--uninstall]" ;;
esac

# WASSUP_SYSTEM_ROOT is only for test-install.sh.
[ ! -e "${WASSUP_SYSTEM_ROOT:-}/usr/bin/wassupd" ] ||
	fail "A package already installed Wassup on this system. Use that one, or remove it first."
systemctl --user show-environment >/dev/null 2>&1 ||
	fail "Wassup needs a systemd user session, and there is none here."
if ! error=$("$here/usr/bin/wassup" --help 2>&1 >/dev/null); then
	fail "$error" "" \
		"Wassup cannot start. It needs GTK 4.18 and libadwaita 1.7 or later, and the" \
		"packages in step 1 of README.md. Nothing was installed."
fi

warn() { printf 'Warning: %s\n' "$1. See the packages in step 1 of README.md." >&2; }
{ [ -d /usr/share/glycin-loaders ] && command -v bwrap >/dev/null; } ||
	warn "photos and stickers will not show without glycin's loaders and bubblewrap"
{ command -v gst-launch-1.0 && gst-inspect-1.0 --exists opusenc && gst-inspect-1.0 --exists autoaudiosrc && gst-inspect-1.0 --exists h264parse; } >/dev/null 2>&1 ||
	warn "video and voice notes will not work without GStreamer and its plugins"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cp -R "$here/usr" "$work/usr"

# In a sed replacement, \, & and the separator are special.
wassup=$(printf %s "$bin/wassup" | sed 's/[\\&|]/\\&/g')
sed -i 's|^ExecStart=.*|ExecStart=%h/.local/bin/wassupd|' "$work/usr/lib/systemd/user/wassupd.service"
sed -i "s|^Exec=[^ ]*|Exec=\"$wassup\"|" "$work"/usr/share/dbus-1/services/*.service "$work"/usr/share/applications/*.desktop

# The daemon keeps the messages here, so no one else may look.
[ -d "$data/wassup" ] || { mkdir -p "$data" && mkdir -m 700 "$data/wassup"; }

# Copies a directory of the tarball and lists its files in the new manifest.
copy() { # FROM TO
	(cd "$work/usr/$1" && find . -type f) | sed 's|^\./||' | while IFS= read -r file; do
		mode=644
		[ ! -x "$work/usr/$1/$file" ] || mode=755
		# install replaces the file, so a program that is running can be updated.
		install -D -m "$mode" "$work/usr/$1/$file" "$2/$file"
		printf '%s\n' "$2/$file" >>"$work/manifest"
	done
}
copy bin "$bin"
copy lib/systemd/user "$units"
copy share "$data"

updating=
if [ -f "$manifest" ]; then
	updating=yes
	grep -vxFf "$work/manifest" "$manifest" >"$work/gone" || :
fi
install -m 644 "$work/manifest" "$manifest"
[ -z "$updating" ] || remove <"$work/gone"

# Lets notifications open the window without logging out first.
busctl --user call org.freedesktop.DBus / org.freedesktop.DBus ReloadConfig >/dev/null 2>&1 || :

started() {
	systemctl --user daemon-reload &&
		systemctl --user enable --now wassupd.socket wassupd.service &&
		{ [ -z "$updating" ] || systemctl --user restart wassupd.service; } &&
		sleep 1 &&
		systemctl --user is-active --quiet wassupd.service
}
started || fail "Wassup is copied, but its service did not start. The reason is in:" \
	"  journalctl --user -u wassupd"

if [ -n "$updating" ]; then
	echo "Wassup is updated. If its window is open, close it and open it again."
else
	echo "Wassup is installed. Open it from the application launcher."
fi
case ":$PATH:" in
*":$bin:"*) ;;
*) echo "To run it from a terminal, use $bin/wassup: that directory is not in your PATH." ;;
esac
