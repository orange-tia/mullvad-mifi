# Security notes

Read this before installing.

## What this does to the router

- **Root access for anyone with USB/ADB** while the DirtyCow trigger files are present
  (`/data/local/tmp/dcow`, `patch.bin`). Remove them when you are done, or accept the risk
  on a single-purpose travel router.
- **The stock web server is patched (in memory)** so that every upload runs
  `/data/local/tmp/x` as root. The patch disappears on reboot; while it is present, anyone
  who can reach port 8000 with the stock admin password can run that file. Change the
  stock password.
- **The boot partition is replaced** to autostart the panel. Keep a dump of the original
  (`INSTALL.md` step 5) — the device has an `abootbak` slot but no boot backup.

## What the VPN does and does not protect

| Traffic | Protected by tunnel | Kill switch | Lockdown |
|---|---|---|---|
| Hotspot clients (clients ON) | yes | yes (blackhole) | yes |
| Hotspot clients (clients OFF) | no | — | no |
| The router's own processes | yes while connected | **no** | **no** |

The daemon on this build has **no firewall**. When the tunnel drops without lockdown, or
when it is off, the router's own traffic (and clients, if lockdown is off) goes out over
cellular in the clear.

## Weak randomness

The device's kernel entropy pool never refills (≈160 bits after boot). The shim makes the
daemon start by reporting a full pool and extending short reads with a userspace stream
seeded from the kernel's remaining bytes, the clock and the thread id. Consequence: the
WireGuard private key generated on this device has **less unpredictability than a normal
Mullvad install**. That key identifies this device to Mullvad; an attacker who could
predict it could impersonate the device. Treat the account's device key as
lower-confidence.

## Panel

- HTTPS with a self-signed certificate generated on the device; browsers will warn.
  Accept the warning once. Without it, the session cookie would travel in clear over the
  hotspot.
- Default credentials `admin/admin` — **change them** (Settings → Panel). Ten wrong
  attempts lock login for a minute.
- Sessions are in memory only; a panel restart logs everyone out.
- The panel listens on all interfaces (so `adb forward` works). It is reachable from the
  hotspot and from the cellular side only if the carrier allows inbound traffic to the
  device (normally not).

## Daemon control socket

`/data/mullvad/run/mullvad-rpc.sock` is world-writable on the device (Android build has no
socket-group support). Any local process can control the VPN.

## No-log policy

- Daemon: stderr discarded by the panel, file logging forced off in the patch, log level
  `Error`.
- Panel: writes nothing but functional state (`settings/`, `tls/`, `panel_auth`, flags).
- The trigger scripts write short status files under `/data/local/tmp`; delete them if you
  care.
- Mullvad's own no-logging policy applies to the account side, as with any client.

## Supply chain

You build everything from source with `tools/build.sh`: this repo's Go/C code, two
vendored crates (`tun`, `gotatun`) with small local edits, and `mullvadvpn-app` at a pinned
commit plus `daemon/standalone-android.patch`. No prebuilt binaries are distributed here.
