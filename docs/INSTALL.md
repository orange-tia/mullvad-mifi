# Installation

Tested on a T‑ELEK / HiMILink 4G MiFi (Android 4.4.4 userdebug). You need:

- a Mac or Linux with `adb`, Go ≥ 1.22, Rust (`cargo`), Android NDK r28+, `protoc`, `curl`
- the router, connected over USB with ADB enabled
- **about 30 minutes** for the first daemon build

> Read [SECURITY.md](SECURITY.md) first. This gives you a root shell on the router and
> rewrites its boot partition.

## 1. Root access (DirtyCow)

Android 4.4 is vulnerable to DirtyCow. We use it to patch **the page cache only** of
`/system/bin/himiwebserver` (the stock web server): the format string
`chown system system %s` becomes `sh /data/local/tmp/x`. Every file upload then runs
`/data/local/tmp/x` as root. Nothing is written to `/system` — **writing to `/system`
hard-resets this device.**

```sh
tools/first-root.sh            # builds dcow, pushes dcow + patch.bin
tools/device-root.sh tools/smoke.sh
adb shell cat /data/local/tmp/root-out.txt     # should print uid=0(root)
```

The patch is lost when `himiwebserver` restarts or the device reboots;
`tools/device-root.sh` re-applies it on every run.

## 2. Build

```sh
tools/build.sh                 # → dist/{wgpanel,libkkshim.so,mullvad-daemon,mullvad-cli,relays.json,ca.crt}
```

Clone size and build time are dominated by `mullvadvpn-app`.

## 3. Install and start

```sh
tools/deploy.sh --restart      # pushes dist/ + UI, installs to /data/mullvad, restarts the panel
adb forward tcp:18443 tcp:8443
open https://127.0.0.1:18443   # admin / admin
```

Before the boot image is patched, nothing starts the panel after a reboot. Start it once by
hand with the root trigger:

```sh
printf '#!/system/bin/sh\n/data/mullvad/bin/wgpanel -action serve &\n' > /tmp/go.sh
tools/device-root.sh /tmp/go.sh
```

## 4. Log in and connect

In the panel: **Settings → Account** → enter your Mullvad account number → *Log in*.
Then **Home → power button**. Turn on *Auto-connect* and *Protect WiFi clients*.

## 5. Autostart <a id="autostart"></a>

The panel is started by `init` from the boot image's ramdisk
(`init.target.rc` gains a `service wgpanel /data/mullvad/bin/wgpanel -action serve`
entry, see `tools/ramdisk/init.target.rc`).

1. **Back up the original boot partition** (if you have not):
   ```sh
   printf '#!/system/bin/sh\nOUT=/data/local/tmp/root-out.txt\ndd if=/dev/block/bootdevice/by-name/boot of=/data/local/tmp/boot.orig.img >>$OUT 2>&1\nchmod 666 $OUT\n' > /tmp/dump.sh
   tools/device-root.sh /tmp/dump.sh
   adb pull /data/local/tmp/boot.orig.img boot.orig.img
   ```
2. Unpack the original ramdisk (`gzip -dc boot.orig.img | tail -c+RAMDISK_SIZE` → extract
   the cpio at the offset given by the header; `tools/repack_boot.py` prints the layout),
   copy `tools/ramdisk/init.target.rc` into the extracted tree.
3. Repack and flash:
   ```sh
   python3 tools/repack_boot.py boot.orig.img /path/to/ramdisk boot.patched.img
   adb push boot.patched.img /data/local/tmp/boot.patched.img
   printf '#!/system/bin/sh\nOUT=/data/local/tmp/root-out.txt\ndd if=/data/local/tmp/boot.patched.img of=/dev/block/bootdevice/by-name/boot bs=4096 >>$OUT 2>&1\nsync\nreboot\n' > /tmp/flash.sh
   tools/device-root.sh /tmp/flash.sh
   ```
4. After the reboot: panel and daemon come up on their own and the tunnel reconnects.

Flash **only** the boot image in a dedicated step — never together with anything touching
`/system`.

## Updating

```sh
git pull && tools/build.sh --panel-only && tools/deploy.sh --restart
```

## Uninstall

```sh
printf '#!/system/bin/sh\nOUT=/data/local/tmp/root-out.txt\nfor p in $(ls /proc | grep -E "^[0-9]+$"); do c=$(cat /proc/$p/cmdline 2>/dev/null); case "$c" in *wgpanel*|*mullvad-daemon*) kill -9 $p;; esac; done\nrm -rf /data/mullvad /data/local/tmp/dcow /data/local/tmp/patch.bin\n' > /tmp/un.sh
tools/device-root.sh /tmp/un.sh
```

Then restore the original boot image from step 1 the same way it was flashed.
