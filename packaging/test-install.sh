#!/bin/sh
# Tests install.sh in a temporary home, with fakes of the programs it runs.
#   packaging/test-install.sh
set -u
here=$(realpath "$(dirname "$0")")
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# A program tree with the real units, launcher and D-Bus service.
tree() { # DIR
	mkdir -p "$1/usr/bin" "$1/usr/lib/systemd/user" "$1/usr/share/dbus-1/services" \
		"$1/usr/share/applications" "$1/usr/share/wassup/fonts" "$1/usr/share/locale/es/LC_MESSAGES"
	cp /usr/bin/sleep "$1/usr/bin/wassup"
	cp /usr/bin/sleep "$1/usr/bin/wassupd"
	cp "$here/wassupd.service" "$here/wassupd.socket" "$1/usr/lib/systemd/user/"
	cp "$here/io.github.MawCeron.Wassup.service" "$1/usr/share/dbus-1/services/"
	cp "$here/io.github.MawCeron.Wassup.desktop" "$1/usr/share/applications/"
	echo font >"$1/usr/share/wassup/fonts/TwemojiCBDT.ttf"
	echo es >"$1/usr/share/locale/es/LC_MESSAGES/wassup.mo"
	cp "$here/install.sh" "$1/" 2>/dev/null
}

setup() {
	rm -rf "$tmp/t"
	mkdir -p "$tmp/t/fake" "$tmp/t/system" "$tmp/t/home"
	t=$tmp/t HOME=$tmp/t/home log=$tmp/t/log
	: >"$log"
	tree "$t/tree"
	# Fails the subcommand named in the file "fail".
	cat >"$t/fake/systemctl" <<-EOF
		#!/bin/sh
		echo "\$*" >>"$log"
		! grep -qx -- "\$2" "$t/fail" 2>/dev/null
	EOF
	# The real gst-inspect writes a cache in the home.
	printf '#!/bin/sh\n' | tee "$t/fake/busctl" >"$t/fake/gst-inspect-1.0"
	# CI runs as root, which install.sh refuses.
	printf '#!/bin/sh\necho 1000\n' >"$t/fake/id"
	chmod +x "$t"/fake/*
}

run() { # TREE [ARGS]: the script's output goes to $t/out
	dir=$1
	shift
	env -u XDG_DATA_HOME -u XDG_CONFIG_HOME HOME="$HOME" PATH="$t/fake:$PATH" \
		WASSUP_SYSTEM_ROOT="$t/system" sh "$dir/install.sh" "$@" >"$t/out" 2>&1
}

manifest() { echo "$HOME/.local/share/wassup/install-manifest"; }
nothing_copied() { [ -z "$(find "$HOME" -type f)" ]; }

test_install() {
	run "$t/tree" &&
		[ -x "$HOME/.local/bin/wassup" ] && [ -x "$HOME/.local/bin/wassupd" ] &&
		[ -f "$HOME/.config/systemd/user/wassupd.socket" ] &&
		[ -f "$HOME/.local/share/wassup/fonts/TwemojiCBDT.ttf" ] &&
		[ -f "$HOME/.local/share/locale/es/LC_MESSAGES/wassup.mo" ] &&
		grep -qx "Exec=\"$HOME/.local/bin/wassup\" --gapplication-service" \
			"$HOME/.local/share/dbus-1/services/io.github.MawCeron.Wassup.service" &&
		# Every file is in the manifest, but the manifest itself.
		[ "$(find "$HOME" -type f ! -name install-manifest | sort)" = "$(sort "$(manifest)")" ] &&
		grep -qx -- "--user enable --now wassupd.socket wassupd.service" "$log"
}

test_private_data() { # The daemon keeps the messages there.
	run "$t/tree" && [ "$(stat -c %a "$HOME/.local/share/wassup")" = 700 ]
}

test_unit_sandbox() {
	run "$t/tree" || return 1
	sed 's|^ExecStart=/usr/bin/wassupd$|ExecStart=%h/.local/bin/wassupd|' "$here/wassupd.service" |
		cmp - "$HOME/.config/systemd/user/wassupd.service" &&
		[ "$(diff "$here/wassupd.service" "$HOME/.config/systemd/user/wassupd.service" | grep -c '^>')" = 1 ]
}

test_home_with_spaces() {
	HOME="$t/my home"
	mkdir -p "$HOME/Documents"
	run "$t/tree" &&
		grep -qx "Exec=\"$HOME/.local/bin/wassup\"" "$HOME/.local/share/applications/io.github.MawCeron.Wassup.desktop" &&
		grep -qx "ExecStart=%h/.local/bin/wassupd" "$HOME/.config/systemd/user/wassupd.service" &&
		run "$t/tree" --uninstall && nothing_copied
}

test_update() {
	echo old >"$t/tree/usr/share/wassup/old"
	run "$t/tree" && [ -f "$HOME/.local/share/wassup/old" ] || return 1
	"$HOME/.local/bin/wassup" 30 &
	pid=$!
	tree "$t/new"
	cp /usr/bin/true "$t/new/usr/bin/wassup"
	: >"$log"
	run "$t/new"
	status=$?
	kill $pid
	[ $status = 0 ] && cmp "$t/new/usr/bin/wassup" "$HOME/.local/bin/wassup" &&
		[ ! -e "$HOME/.local/share/wassup/old" ] &&
		grep -qx -- "--user restart wassupd.service" "$log"
}

test_uninstall() {
	run "$t/tree" || return 1
	mkdir -p "$HOME/.local/share/wassup/accounts" "$HOME/.config/wassup"
	echo x >"$HOME/.local/share/wassup/accounts/x"
	echo x >"$HOME/.config/wassup/config.json"
	cp "$(manifest)" "$t/installed"
	run "$t/tree" --uninstall || return 1
	while IFS= read -r file; do [ ! -e "$file" ] || return 1; done <"$t/installed"
	[ ! -e "$(manifest)" ] && [ -f "$HOME/.local/share/wassup/accounts/x" ] &&
		[ -f "$HOME/.config/wassup/config.json" ] &&
		grep -qx -- "--user disable --now wassupd.socket wassupd.service" "$log" &&
		grep -qF "$HOME/.local/share/wassup" "$t/out"
}

test_uninstall_absent() {
	mkdir -p "$HOME/.local/bin"
	echo mine >"$HOME/.local/bin/wassup"
	! run "$t/tree" --uninstall && grep -q "Wassup is not installed here" "$t/out" &&
		[ -f "$HOME/.local/bin/wassup" ]
}

test_old_libraries() {
	printf '#!/bin/sh\nexit 127\n' >"$t/tree/usr/bin/wassup"
	! run "$t/tree" && grep -q "GTK 4.18" "$t/out" && grep -q "libadwaita 1.7" "$t/out" && nothing_copied
}

test_packaged() {
	mkdir -p "$t/system/usr/bin"
	: >"$t/system/usr/bin/wassupd"
	! run "$t/tree" && grep -q "package" "$t/out" && nothing_copied
}

test_root() {
	printf '#!/bin/sh\necho 0\n' >"$t/fake/id"
	chmod +x "$t/fake/id"
	! run "$t/tree" && grep -q "without sudo" "$t/out" && nothing_copied
}

test_no_systemd() {
	echo show-environment >"$t/fail"
	! run "$t/tree" && grep -q "systemd user session" "$t/out" && nothing_copied
}

test_service_fails() {
	echo is-active >"$t/fail"
	! run "$t/tree" && grep -q "journalctl --user -u wassupd" "$t/out"
}

failed=0 count=0
# shellcheck disable=SC2013
for name in $(sed -n 's/^\(test_[a-z_]*\)() {.*/\1/p' "$0"); do
	setup
	count=$((count + 1))
	if "$name"; then
		echo "ok   $name"
	else
		echo "FAIL $name"
		sed 's/^/     /' "$t/out" 2>/dev/null
		failed=$((failed + 1))
	fi
done
echo "$((count - failed)) of $count passed"
[ $failed = 0 ]
