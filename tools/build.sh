#!/usr/bin/env bash
# Build everything for the router: panel (Go, armv7 static), KitKat shim (C) and the
# patched Mullvad daemon + CLI (Rust, armv7 Android). Output lands in dist/.
#
# Requirements: Go >= 1.22, Rust (cargo), Android NDK r28+, protoc on PATH.
# Usage: tools/build.sh [--daemon-only] [--panel-only]
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DIST="$ROOT/dist"
mkdir -p "$DIST"

NDK="${NDK:-${ANDROID_NDK_HOME:-$HOME/Library/Android/sdk/ndk/28.2.13676358}}"
NDK_BIN="$NDK/toolchains/llvm/prebuilt/darwin-x86_64/bin"
TOOLCHAIN="${RUST_TOOLCHAIN:-+1.100.0}"
TARGET=armv7-linux-androideabi

build_panel() {
  echo "==> panel"
  (cd "$ROOT/panel" && CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 \
     go build -trimpath -ldflags="-s -w" -o "$DIST/wgpanel" .)
}

build_shim() {
  echo "==> KitKat shim"
  "$NDK_BIN/armv7a-linux-androideabi21-clang" -shared -fPIC -O2 -w \
     -o "$DIST/libkkshim.so" "$ROOT/shim/kkshim.c"
}

build_daemon() {
  echo "==> mullvad-daemon / mullvad-cli (this takes a while the first time)"
  SRC="${MULLVAD_SRC:-$ROOT/../mullvadvpn-app}"
  if [ ! -d "$SRC/.git" ]; then
    git clone https://github.com/mullvad/mullvadvpn-app.git "$SRC"
  fi
  ( cd "$SRC"
    git checkout -q "$(cat "$ROOT/daemon/BASE_COMMIT.txt")"
    git apply "$ROOT/daemon/standalone-android.patch"
    mkdir -p vendor
    rm -rf vendor/tun vendor/gotatun
    cp -R "$ROOT/daemon/vendor/tun" "$ROOT/daemon/vendor/gotatun" vendor/
  )
  ( cd "$SRC"
    export NDK PATH="$PATH:$NDK_BIN:/opt/homebrew/bin"
    export CC_armv7_linux_androideabi="$NDK_BIN/armv7a-linux-androideabi21-clang"
    export AR_armv7_linux_androideabi="$NDK_BIN/llvm-ar"
    # cc-rs wants a bare linker name here, not a full path
    export CARGO_TARGET_ARMV7_LINUX_ANDROIDEABI_LINKER=armv7a-linux-androideabi21-clang
    cargo "$TOOLCHAIN" build --release --target "$TARGET" -p mullvad-daemon -p mullvad-cli
    cp "target/$TARGET/release/mullvad-daemon" "$DIST/mullvad-daemon"
    cp "target/$TARGET/release/mullvad" "$DIST/mullvad-cli"
    cp dist-assets/ca.crt "$DIST/ca.crt"   # Mullvad API root CA
  )
}

case "${1:-all}" in
  --daemon-only) build_daemon ;;
  --panel-only)  build_panel; build_shim ;;
  *) build_panel; build_shim; build_daemon ;;
esac

ls -la "$DIST"
echo "done: $DIST"
