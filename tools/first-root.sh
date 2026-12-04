#!/usr/bin/env bash
# One-time device preparation over adb (device must have ADB enabled, userdebug):
#  - builds and pushes the DirtyCow root trigger (needs the Android NDK)
#  - creates /dev/net/tun is done by the panel itself on every start
# Usage: tools/first-root.sh
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
NDK="${NDK:-$HOME/Library/Android/sdk/ndk/28.2.13676358}"
CC="$NDK/toolchains/llvm/prebuilt/darwin-x86_64/bin/armv7a-linux-androideabi21-clang"
"$CC" -O2 -pie -o /tmp/dcow "$ROOT/tools/dcow.c"
adb push /tmp/dcow /data/local/tmp/dcow >/dev/null
adb push "$ROOT/tools/patch.bin" /data/local/tmp/patch.bin >/dev/null
adb shell "chmod 755 /data/local/tmp/dcow; chmod 666 /data/local/tmp/patch.bin"
echo "ready. test with: tools/device-root.sh tools/smoke.sh"
