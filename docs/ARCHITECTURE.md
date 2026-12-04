# Architecture

## Processes on the router

```
init (patched boot image)
└── /data/mullvad/bin/wgpanel -action serve        (root, class main)
    ├── HTTPS :8443  ── JSON API + static UI from resources/html/
    ├── gRPC client ── unix:///data/mullvad/run/mullvad-rpc.sock
    ├── watchdog: daemon alive? routing in sync? LED state?
    └── /data/mullvad/bin/mullvad-daemon           (child, LD_PRELOAD=libkkshim.so)
        └── WireGuard userspace tunnel (tunX)
```

Everything lives under `/data/mullvad` (persistent, writable, never `/system`):

| Path | Purpose |
|---|---|
| `bin/wgpanel` | the panel |
| `bin/mullvad-daemon`, `bin/mullvad-cli` | official daemon + CLI (patched build) |
| `bin/libkkshim.so` | KitKat libc shim |
| `resources/html/` | web UI files |
| `resources/relays.json`, `resources/ca.crt` | bundled relay list + Mullvad CA |
| `settings/ cache/ run/ logs/` | daemon dirs via `MULLVAD_*` env vars |
| `tls/` | self-signed panel certificate (generated on first boot) |
| `panel_auth` | panel `user:pass` (absent = `admin/admin`) |
| `clients_enabled` | flag file: route hotspot clients through the tunnel |
| `lockdown` | flag file: block clients whenever the tunnel is down |

## Panel (`panel/`)

Go, ~1300 lines, no web framework. Split by concern:

| File | Responsibility |
|---|---|
| `wgpanel.go` | constants, paths, daemon supervision, LED helpers, cached status, CLI/env helpers |
| `mvclient.go` | gRPC client: status, relay list, connect/disconnect, relay settings, account |
| `options.go` | DAITA, quantum resistance, multihop (+ entry), obfuscation, IPv6, MTU |
| `api.go` | auth + all `/api/*` endpoints |
| `routing.go` | policy routing + iptables for hotspot clients, reconciled every 2 s |
| `serve.go` | HTTPS server, TLS cert generation, watchdog loop |
| `mvpb/` | generated protobuf/gRPC code from `management_interface.proto` |

The panel never parses CLI output: every read and write goes through the daemon's typed
gRPC management interface.

## Routing hotspot clients through the tunnel

Two facts about rule priorities on this device make reconciliation necessary every cycle:

- **netd renumbers its rules** on every network registration. A rule added once at the right
  priority silently ends up *behind* netd's cellular rule later, which is exactly how client
  traffic once started bypassing the tunnel. The panel therefore re-reads `ip rule` every
  2 s and moves its rule if it no longer sits directly above netd's LAN rule.
- **Android's generic `from all lookup main`** sits in front of the daemon's own
  `not fwmark … lookup <tunnel table>` rule, so the router's own traffic would never use
  the tunnel. While the tunnel is up the panel adds a copy of that rule in front of
  `lookup main`, plus `to 192.168.100.0/24 lookup main` ahead of it — without the second
  rule the router would send packets *to* hotspot clients (DNS replies) into the tunnel.

Android's `netd` pins hotspot clients (`192.168.100.0/24`) to a cellular routing table
with a priority that **changes** on every network registration. The panel therefore:

1. reads `ip rule`, finds netd's rule for the LAN and takes the slot **one above it**
   (`clientRulePrio()`), then adds `from 192.168.100.0/24 lookup 1051`;
2. fills table `1051` with:
   - `default dev tunX metric 10` (the tunnel),
   - `blackhole default metric 2000` (the kill switch),
   - `192.168.100.0/24 dev bridge1` (LAN stays local);
3. adds `MASQUERADE` out of `tunX`, `FORWARD` accepts (netd's FORWARD policy is DROP),
   and DNATs client DNS (port 53) to Mullvad DNS `10.64.0.1` through the tunnel.

`syncRouting()` reconciles this with the current state:

| State | Clients |
|---|---|
| clients ON + tunnel up | through the tunnel |
| clients ON + lockdown + tunnel down | **blackhole** (no leak) |
| clients OFF, or tunnel down without lockdown | direct cellular |

The daemon's own fwmark-based routing is left untouched.

## Lockdown

Upstream's daemon refuses lockdown on Android ("handled by the OS"), and this build has no
firewall. The panel owns lockdown instead: the `lockdown` flag makes `syncRouting()` keep
the blackhole in place whenever the tunnel is down. It covers hotspot clients only.

## LEDs

| LED node | Meaning |
|---|---|
| `/sys/class/leds/4g_1/brightness` (green) | tunnel connected |
| `/sys/class/leds/4g_2/brightness` (red) | solid: lockdown blocking · blinking: connecting / error |

## Daemon build

See [DAEMON-PATCH.md](DAEMON-PATCH.md). In short: the Android target normally depends on
VpnService/JNI; the patch switches those code paths to their Linux equivalents (netlink
routing, `/dev/net/tun`), honours the `MULLVAD_*` directory overrides, and enables the
gRPC client for `mullvad-cli`.

## Why a shim?

The binaries are built against API 21 but run on Android 4.4 (API 19). KitKat's libc lacks
`signal`, `sigemptyset`, `epoll_create1`, `sendmmsg`, `recvmmsg`, `dl_iterate_phdr`, and
its entropy pool never refills — which makes the Rust `getrandom` crate block forever. See
[TROUBLESHOOTING.md](TROUBLESHOOTING.md) for the full story.
