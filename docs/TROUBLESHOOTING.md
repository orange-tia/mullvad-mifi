# Troubleshooting

Everything here was hit for real on the device.

## "CANNOT LINK EXECUTABLE: cannot locate symbol `signal`"
The binaries are built against API 21, the router runs Android 4.4 (API 19). KitKat's libc
lacks `signal`, `sigemptyset`, `epoll_create1`, `sendmmsg`, `recvmmsg`, `dl_iterate_phdr`.
They are provided by `libkkshim.so` via `LD_PRELOAD` — the panel sets it when it starts the
daemon. If you run the daemon or CLI by hand, export it yourself.

## Daemon runs but every RPC call hangs forever
Three separate causes, all entropy:

1. **The kernel pool never refills.** `/proc/sys/kernel/random/entropy_avail` sits around
   160 bits after boot and does not grow. Writing to `/dev/random` credits almost nothing.
2. The Rust `getrandom` crate polls `RNDGETENTCNT` on `/dev/urandom` and **refuses to read
   until the kernel reports enough entropy**. The shim answers that ioctl with 4096.
3. A synchronous read that blocks inside an async task can stall the daemon's whole
   runtime (no thread left in `epoll_wait`), which is why the hang looked like an RPC bug.

Diagnosis that worked: run the daemon in the foreground with `-vvvv` and read
`/proc/<pid>/task/*/wchan`. The shim also extends short urandom reads with a userspace
ChaCha20 stream seeded from whatever the kernel did provide.

## Connect fails with `start_tunnel_error` → "invalid configuration"
`vendor/tun` used its Android platform module, which expects a fd from VpnService. Fixed by
compiling the Linux module for Android (`daemon/vendor/tun`).

## Panel shows "daemon-down" although the daemon is running
Old build. The panel now reports `daemon: true, state: error, error: "daemon not responding"`
in that case. Almost always the RPC hang above.

## `relay set location us ny` → "Invalid location argument"
Location arguments are **codes**, not names: country `us`, city `nyc`, hostname
`us-nyc-wg-001`. The UI passes codes.

## `SetObfuscationSettings` → "invalid udp2tcp settings"
The call replaces the whole obfuscation settings; mode-specific sub-settings (ports) must be
sent along. The panel clones the current settings and only changes `selected_obfuscation`.

## Auto-connect reads "off" after every daemon start
Upstream forces `auto_connect = false` on Android at load time ("managed by Android").
Removed in the patch.

## Lockdown toggle → "Setting Lockdown mode on Android is not supported"
Expected from the daemon. The panel implements lockdown itself for hotspot clients.

## The root trigger stops answering (stock web UI hangs)
`himiwebserver` is single-threaded and runs the trigger script synchronously. A script
that hangs (e.g. a CLI call against a stuck daemon) hangs the web server with it. Reboot,
and keep trigger scripts non-blocking: background long commands, sleep, then read output
from a file.

## "Page isn't redirecting properly" on the panel
An old build served `/index.html` through `http.FileServer`, which redirects it to `./`.
`/` and `/index.html` are now served directly.

## Panel blank / empty page after a deploy
A directory was pushed into an existing staging directory, so the copy produced nested or
empty files. `tools/deploy.sh` pushes files one by one; verify with
`curl -sk https://127.0.0.1:18443/ | wc -c`.

## Old panel still running after an update
`init` restarts the panel the instant it is killed. If the binary is swapped **after** the
kill, init relaunches the old one. Always copy first, then kill (the order used in
`tools/deploy.sh`).

## Clients cannot load large pages / TCP stalls
This kernel's iptables has no `TCPMSS` target, so MSS cannot be clamped to the tunnel MTU
(1280). Clients depend on path-MTU discovery. Workarounds: set a larger tunnel MTU in
Settings → Advanced (packets over the MTU are dropped instead), or lower the client's MTU.

## Flags not showing in the country list
Flag emoji are absent in many browsers. The UI uses flag images from `flagcdn.com` and
falls back to a country-code badge when offline.

## Device hard-resets
Something wrote to `/system`. Never remount `/system` read-write; the DirtyCow patch is
page-cache only on purpose.

## Useful on-device commands (as root, via `tools/device-root.sh`)
```sh
export LD_PRELOAD=/data/mullvad/bin/libkkshim.so MULLVAD_SETTINGS_DIR=/data/mullvad/settings \
       MULLVAD_CACHE_DIR=/data/mullvad/cache MULLVAD_LOG_DIR=/data/mullvad/logs \
       MULLVAD_RESOURCE_DIR=/data/mullvad/resources \
       MULLVAD_RPC_SOCKET_PATH=/data/mullvad/run/mullvad-rpc.sock
/data/mullvad/bin/mullvad-cli status          # background it + sleep: see note above
/data/mullvad/bin/mullvad-cli relay get
/data/mullvad/bin/mullvad-cli tunnel get
ip rule show; ip route show table 1051
iptables -t nat -S; iptables -S FORWARD
cat /proc/sys/kernel/random/entropy_avail
```
