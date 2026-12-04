#!/bin/sh
# Makes the disk image of a macOS archive: Pail.app next to a link to
# Applications, to drag one onto the other. Runs on a Mac.
#
#   make-dmg.sh <Pail-v…-darwin-<arch>.zip> <Pail-v…-darwin-<arch>.dmg> <version>
#
# The image is opened again and compared with the archive, and its pail is
# run when the Mac can run the architecture.
set -eux

zip=$1
dmg=$2
version=$3

work=$(mktemp -d)
mount=
cleanup() {
	[ -z "$mount" ] || hdiutil detach "$mount" -force >/dev/null 2>&1 || true
	rm -rf "$work"
}
trap cleanup EXIT

mkdir "$work/src" "$work/stage"
ditto -x -k "$zip" "$work/src"
# The archive unpacks into a folder named Pail.
app=$work/src/Pail/Pail.app
test -d "$app"
ditto "$app" "$work/stage/Pail.app"
ln -s /Applications "$work/stage/Applications"

# hdiutil can find the volume busy for a moment after it is written.
rm -f "$dmg"
n=0
until hdiutil create -quiet -volname Pail -srcfolder "$work/stage" -fs HFS+ -format UDZO -imagekey zlib-level=9 "$dmg"; do
	n=$((n + 1))
	[ "$n" -lt 5 ] || exit 1
	rm -f "$dmg"
	sleep 3
done

hdiutil verify -quiet "$dmg"
mount=$work/mnt
mkdir "$mount"
hdiutil attach -quiet -readonly -nobrowse -mountpoint "$mount" "$dmg"
diff -r "$app" "$mount/Pail.app"
test "$(readlink "$mount/Applications")" = /Applications
test -x "$mount/Pail.app/Contents/MacOS/pail"

case "$zip" in
*-arm64.zip) arch=arm64 ;;
*) arch=x86_64 ;;
esac
host=$(uname -m)
if [ "$arch" = "$host" ] || { [ "$arch" = x86_64 ] && arch -x86_64 /usr/bin/true 2>/dev/null; }; then
	test "$("$mount/Pail.app/Contents/MacOS/pail" version)" = "pail $version"
	test "$("$mount/Pail.app/Contents/MacOS/pail-desktop" --version)" = "Pail $version"
fi
hdiutil detach "$mount" -quiet || hdiutil detach "$mount" -force -quiet
mount=
echo "made $dmg"
