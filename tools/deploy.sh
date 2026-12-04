#!/usr/bin/env bash
# Push dist/ to the router and (re)start the panel from /data/mullvad using the root
# trigger. Requires a running tools/build.sh output in dist/ and an already-rooted
# device (see docs/INSTALL.md for the first-time steps).
#
# Usage: tools/deploy.sh [--restart]
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DIST="$ROOT/dist"
[ -f "$DIST/wgpanel" ] || { echo "run tools/build.sh first"; exit 1; }

STAGE=/data/local/tmp/mm-stage
adb shell "mkdir -p $STAGE"
adb push "$DIST/wgpanel"        "$STAGE/wgpanel"        >/dev/null
adb push "$DIST/libkkshim.so"   "$STAGE/libkkshim.so"   >/dev/null
adb push "$DIST/mullvad-daemon" "$STAGE/mullvad-daemon" >/dev/null
adb push "$DIST/mullvad-cli"    "$STAGE/mullvad-cli"    >/dev/null
adb push "$DIST/relays.json"    "$STAGE/relays.json"    >/dev/null
adb push "$DIST/ca.crt"         "$STAGE/ca.crt"         >/dev/null
for f in index.html login.html app.js app.css; do
  adb push "$ROOT/panel/resources/html/$f" "$STAGE/$f" >/dev/null
done

cat > /tmp/mm-install.sh <<'EOS'
#!/system/bin/sh
B=/data/mullvad; S=/data/local/tmp/mm-stage
OUT=/data/local/tmp/root-out.txt
mkdir -p $B/bin $B/resources/html $B/run $B/tls $B/settings $B/cache $B/logs
# replace files first, THEN restart: init relaunches the old binary if killed before the swap
for f in wgpanel libkkshim.so mullvad-daemon mullvad-cli; do
  cp $S/$f $B/bin/$f.new && chmod 755 $B/bin/$f.new && mv $B/bin/$f.new $B/bin/$f
done
cp $S/relays.json $S/ca.crt $B/resources/ && chmod 644 $B/resources/relays.json $B/resources/ca.crt
for f in index.html login.html app.js app.css; do cp $S/$f $B/resources/html/$f; done
chmod 644 $B/resources/html/*
rm -rf $S
EOS
if [ "${1:-}" = "--restart" ]; then
  cat >> /tmp/mm-install.sh <<'EOS'
for p in $(ls /proc | grep -E '^[0-9]+$'); do
  c=$(cat /proc/$p/cmdline 2>/dev/null); case "$c" in *wgpanel*) kill -9 $p 2>/dev/null;; esac
done
EOS
fi
echo "ls -la $B/bin $B/resources/html > $OUT; chmod 666 $OUT" >> /tmp/mm-install.sh
"$ROOT/tools/device-root.sh" /tmp/mm-install.sh
sleep 2; adb shell cat /data/local/tmp/root-out.txt
