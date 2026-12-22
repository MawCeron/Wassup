#!/bin/sh
# Repacks the RPM's files as a tarball for other distributions, and prints
# its path. See docs/packaging.md.
#   packaging/tarball.sh RPM [OUTDIR]
set -eu
rpm=$(realpath "$1")
out=$(realpath "${2:-.}")
here=$(realpath "$(dirname "$0")")

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

name=wassup-$(rpm -qp --qf '%{VERSION}-linux-%{ARCH}' "$rpm")
mkdir "$work/$name"
cd "$work/$name"
rpm2cpio "$rpm" | cpio -idm --quiet
rm -rf usr/lib/.build-id usr/lib/systemd/user-preset usr/share/doc
cp "$here/tarball-README.md" README.md
cp "$here/install.sh" .
tar -C "$work" --owner=0 --group=0 --sort=name -cJf "$out/$name.tar.xz" "$name"
echo "$out/$name.tar.xz"
