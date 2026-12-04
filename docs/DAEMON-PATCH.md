# Daemon patch (mullvadvpn-app → standalone Android daemon)

`daemon/standalone-android.patch` applies to `mullvadvpn-app` at the commit in
`daemon/BASE_COMMIT.txt`. Upstream's Android target is an app: it needs a `JavaVM`,
a `Context`, and a `VpnService` to create the TUN and set routes. None of that exists
for a root daemon on a router, so the patch swaps those code paths for their Linux
counterparts. Local edits are marked `LOCAL` in comments; disabled Android branches use
`#[cfg(any())]`.

## The idea

For every place where upstream branches on `target_os = "android"`, either:

- **fall through to the Linux implementation** (most cases), by widening the `cfg` to
  `any(target_os = "linux", target_os = "android")`, or
- **disable the Android-only code** when there is nothing to fall back to
  (JNI, `Context`, VpnService, split tunneling, lockdown).

## By area

### TUN device
- `vendor/tun` (upstream crate `tun`, WTFPL): `platform/mod.rs` compiles the **Linux**
  platform module for Android and drops the Android one, which only wraps a fd handed
  over by VpnService (`Device::new` → `InvalidConfig` otherwise).
- `vendor/gotatun` (MPL-2.0): `SO_MARK`/fwmark plumbing enabled so the WireGuard UDP
  socket is exempt from the tunnel's own policy routing.
- `talpid-tunnel`: the unix `/dev/net/tun` provider is used for Android.
- `talpid-wireguard`: non-Android `start()` (no route-wait, no `open_tun` via VpnService);
  userspace WireGuard forced; kernel WireGuard and NetworkManager stay Linux-only.

### Paths and RPC
- `mullvad-paths`: Linux defaults on Android; **`MULLVAD_SETTINGS_DIR`, `CACHE_DIR`,
  `LOG_DIR`, `RESOURCE_DIR`, `RPC_SOCKET_PATH` are honoured** — the panel sets them all
  under `/data/mullvad`.
- `mullvad-management-interface`: the gRPC client is enabled for Android (needed by
  `mullvad-cli` and, in this project, by the Go panel).
- Socket group lookup disabled (needs `getgrnam_r`, API 24).

### Routing and networking
- `talpid-routing`: Linux **netlink** route manager instead of the VpnService/inotify one.
- `talpid-core`: `LinuxNetworkingIdentifiers` (fwmark, table id) provided on Android;
  the JNI `ConnectivityListener` is replaced by the netlink offline monitor.
- `restart_tunnel` is a no-op (it would only open and drop a TUN fd here).
- API traffic follows the desktop behaviour: through the tunnel when connected.

### Daemon and CLI
- `DaemonConfig.android_context` removed; `rpc_uniqueness_check` and `cleanup` enabled.
- **File logging forced off** (upstream default would write `daemon.log`).
- CLI: `lockdown` and `split-tunnel` subcommands are gated off — they have no
  implementation without the Android framework. DAITA / quantum / obfuscation subcommands
  are gated off in the CLI too, but work over gRPC (the panel uses them).
- `settings/mod.rs`: the "auto-connect is managed by Android" override that forced
  `auto_connect = false` on every start is removed.

### Firewall — the important gap
`talpid-core/src/firewall/android.rs` is a stub upstream (every method `Ok(())`). So this
build has **no kill switch, no lockdown, no allow-LAN enforcement**. This project
implements client-side protection in the panel instead (see
[ARCHITECTURE.md](ARCHITECTURE.md)); the router's own traffic is not covered.

## Building

`tools/build.sh` clones upstream, checks out the base commit, applies the patch and drops
the two vendored crates into `vendor/`. Linker notes:

- `CARGO_TARGET_ARMV7_LINUX_ANDROIDEABI_LINKER` must be a **bare name**
  (`armv7a-linux-androideabi21-clang` on `PATH`); a full path fails in cc-rs.
- Build against API 21 (lowest the NDK supports); the runtime gaps to API 19 are covered
  by `shim/kkshim.c`.

## Upstreaming

None of this is upstreamable as-is: it exists to remove Android framework dependencies,
which upstream's app needs. The patch is maintained against one pinned commit.
