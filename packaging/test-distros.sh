#!/bin/sh
# Opens the UI of the tarball and of the .deb on each distribution they are
# for, with the invented account of demodaemon, and saves a picture of each
# window to look at. The tarball gets the packages its README names, and apt
# installs what the .deb asks for. Needs podman, go and python3.
#   packaging/test-distros.sh TARBALL DEB [OUTDIR]
set -eu
tarball=$(realpath "$1")
deb=$(realpath "$2")
out=$(realpath "${3:-.}")
here=$(realpath "$(dirname "$0")")

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir "$work/media" "$work/app"
tar -C "$work/app" --strip-components=1 -xJf "$tarball"
(cd "$here/../daemon" && CGO_ENABLED=0 go build -o "$work/demodaemon" ./cmd/demodaemon)
python3 "$here/screenshots/art.py" "$work/media" >/dev/null
python3 -c 'import sys; from PIL import Image; Image.open(sys.argv[1]).resize((512, 512)).save(sys.argv[2])' \
	"$work/media/avatar-ana.jpg" "$work/media/sticker.webp"

# The install commands, as someone would copy them from the README.
debian=$(sed -n '/^ *Debian:/,/^ *Ubuntu:/s/^ *sudo apt install //p' "$here/tarball-README.md")
ubuntu=$(sed -n '/^ *Ubuntu:/,/^ *Arch:/s/^ *sudo apt install //p' "$here/tarball-README.md")
pacman=$(sed -n 's/^ *sudo pacman -S --needed //p' "$here/tarball-README.md")

cat >"$work/run.sh" <<'EOF'
export XDG_RUNTIME_DIR=/tmp/run DISPLAY=:9 GDK_BACKEND=x11
mkdir -m 700 /tmp/run
mkdir -p ~/.local/state/wassup
printf '[window]\nwidth=1000\nheight=1500\nmaximized=false\nchat=120363000000000010@g.us\n' >~/.local/state/wassup/ui.ini
Xvfb :9 -screen 0 1000x1500x24 >/dev/null 2>&1 &
/demodaemon -media /media -sticker /media/sticker.webp &
sleep 1
XDG_DATA_DIRS=$2/share:/usr/share "$2/bin/wassup" >/tmp/log 2>&1 &
ui=$!
sleep 10
import -window root "/out/$1.png"
cat /tmp/log
# What sending GIFs and making stickers with sound need from GStreamer.
for element in parsebin h264parse mp4mux matroskamux decodebin videorate videoflip videocrop \
	videoscale audiomixer rawaudioparse opusenc oggmux autoaudiosrc; do
	gst-inspect-1.0 --exists $element || { echo "GStreamer has no $element"; exit 1; }
done
kill -0 $ui && ! grep -E "couldn't load|symbol lookup error|CRITICAL" /tmp/log >/dev/null
EOF

try() { # NAME IMAGE PREFIX INSTALL
	if podman run --rm --security-opt label=disable --security-opt seccomp=unconfined --security-opt unmask=ALL \
		-v "$work/app:/app:ro" -v "$work/media:/media:ro" -v "$work/demodaemon:/demodaemon:ro" \
		-v "$deb:/wassup.deb:ro" -v "$work/run.sh:/run.sh:ro" -v "$out:/out" "$2" \
		sh -c "{ $4; } >/dev/null 2>&1 || { echo 'the packages did not install'; exit 1; }; sh /run.sh $1 $3" \
		>"$out/$1.log" 2>&1; then
		echo "$1: ok"
	else
		echo "$1: FAILED, see $out/$1.log"
		return 1
	fi
}
apt_get="apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends xvfb imagemagick fonts-dejavu-core adwaita-icon-theme"
pids=
try debian docker.io/library/debian:13 /app/usr "$apt_get $debian" & pids="$pids $!"
try debian-deb docker.io/library/debian:13 /usr "$apt_get /wassup.deb" & pids="$pids $!"
try ubuntu docker.io/library/ubuntu:26.04 /app/usr "$apt_get $ubuntu" & pids="$pids $!"
try ubuntu-deb docker.io/library/ubuntu:26.04 /usr "$apt_get /wassup.deb" & pids="$pids $!"
try arch docker.io/library/archlinux:latest /app/usr \
	"pacman -Syu --noconfirm --needed $pacman xorg-server-xvfb imagemagick ttf-dejavu adwaita-icon-theme" & pids="$pids $!"
status=0
for pid in $pids; do
	wait "$pid" || status=1
done
exit $status
