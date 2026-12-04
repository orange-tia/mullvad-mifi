# mullvad-mifi

Run the **official Mullvad VPN daemon** on a cheap Android-based 4G MiFi router
(T‑ELEK / HiMILink, Qualcomm MSM8916, Android 4.4, kernel 3.10) and give every device on
the hotspot a kill-switched VPN — with a phone-friendly web panel to control it.

```
            ┌─ Wi-Fi / USB clients (192.168.100.0/24) ─┐
            │   policy rule → table 1051 → default dev tunX  (blackhole beneath = kill switch)
            ▼                                            │
   bridge1 ──► NAT + DNS→10.64.0.1 ──► tunX ══ WireGuard ══► Mullvad relay ──► Internet
                                            ▲
                                   mullvad-daemon (official, patched)
                                            ▲  gRPC (unix socket)
                                     wgpanel (Go)  ──► HTTPS :8443 UI, LEDs, routing
```

## What you get

| Piece | What it is |
|---|---|
| `panel/` | **wgpanel** — small Go service: JSON API + static UI, talks to the daemon over its gRPC management socket (no CLI parsing). supervises the daemon, routes hotspot clients, drives the LEDs. |
| `panel/resources/html/` | The web UI (mobile-first, Mullvad-style): power button, country → city → server picker, lockdown, auto-connect, DAITA, quantum resistance, multihop, obfuscation, MTU, account login/logout, panel password. |
| `daemon/` | Patch that makes the official `mullvad-daemon` / `mullvad-cli` build and run as a **standalone root daemon on Android without VpnService** (netlink routing, `/dev/net/tun`). |
| `shim/` | `libkkshim.so` — KitKat libc compatibility (missing symbols, entropy stall). Loaded via `LD_PRELOAD`. |
| `tools/` | Build, deploy, root-trigger and boot-image scripts. |

## Screenshots

Taken from a phone-sized viewport against the live router. IPs and the account number are masked.

| | | |
|---|---|---|
| ![Home — connected](docs/screenshots/home.png) | ![Location](docs/screenshots/location.png) | ![Cities](docs/screenshots/cities.png) |
| Home: power button, exit location, server in use | Country list (tap to drill down) | Cities in a country, with server counts |

| | |
|---|---|
| ![Settings](docs/screenshots/advanced.png) | ![Account](docs/screenshots/account.png) |
| Lockdown, auto-connect, DAITA, quantum resistance, multihop, obfuscation, MTU, IPv6 | Account login/logout, panel password |

![Sign in](docs/screenshots/login.png)

## Features

- Official Mullvad client: account login, full relay list, automatic server selection
- Hotspot clients routed through the tunnel; **no leaks** when the tunnel drops (blackhole)
- Lockdown mode (block all client traffic unless connected) — enforced by the panel
- LED status: green = connected, red solid = lockdown blocking, red blink = connecting
- Auto-connect at boot (reflashed boot image starts the panel from `/data/mullvad`)
- HTTPS panel with user/password (default `admin`/`admin`), reachable over `adb forward`
- No-log policy: daemon stderr discarded, file logging disabled, panel writes nothing
  but functional state

## Known limitations (please read)

- **No firewall in the daemon** on this build (Android firewall is a stub upstream). The
  kill switch and lockdown protect **hotspot clients only** — the router's own traffic is
  not blocked.
- **No TCP MSS clamp** on this kernel (iptables lacks the `TCPMSS` target). Large client
  packets rely on path-MTU discovery.
- **Weak entropy**: the kernel's entropy pool never refills on this device (~160 bits).
  The shim reports a full pool and extends short reads with a userspace ChaCha20 stream.
- Control socket is world-writable on the device (single-user appliance).
- The `LD_PRELOAD` shim overrides a handful of libc symbols — review `shim/kkshim.c` if
  that worries you.

## Quick start

```sh
tools/first-root.sh                 # pushes the DirtyCow trigger (one time)
tools/build.sh                      # panel + shim + daemon → dist/
tools/deploy.sh --restart           # install to /data/mullvad and start
adb forward tcp:18443 tcp:8443
open https://127.0.0.1:18443        # admin / admin — change it in Settings
```

To survive a reboot you also need the patched boot image (autostart): see
[docs/INSTALL.md](docs/INSTALL.md#autostart).

Full documentation: [docs/](docs/)

- [Architecture](docs/ARCHITECTURE.md) — how the pieces fit, routing, kill switch, LED
- [Install](docs/INSTALL.md) — step by step, including root and autostart
- [Panel API](docs/PANEL-API.md) — every JSON endpoint
- [Daemon patch](docs/DAEMON-PATCH.md) — what was changed in mullvadvpn-app and why
- [Troubleshooting](docs/TROUBLESHOOTING.md) — symptoms and fixes found the hard way
- [Security notes](docs/SECURITY.md) — what is and is not protected

## Supported hardware

Only tested on **T‑ELEK / HiMILink 4G MiFi, HW1.2, Android 4.4.4 userdebug, kernel
3.10.28** (ADB serial family `29d2b866`). The daemon build should work on any rooted
armv7 Android 4.4 device with `/dev/net/tun`; the panel's routing and LED paths are
specific to this firmware.

## Licences

- `panel/`, `shim/`, `tools/`: MIT (see LICENSE).
- `daemon/vendor/tun` (WTFPL) and `daemon/vendor/gotatun` (MPL-2.0) are vendored from their
  upstream crates with small local changes.
- `daemon/standalone-android.patch` patches [mullvad/mullvadvpn-app](https://github.com/mullvad/mullvadvpn-app)
  (GPL-3.0). The patch is provided under the same terms; the built daemon is a derivative
  of that project.
- `tools/dcow.c` is the well-known Android DirtyCow proof of concept.
