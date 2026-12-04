> **Local fork (standalone Android build):** identical to gotatun 0.10.3 from crates.io except that the
> `SO_MARK`/fwmark plumbing is also enabled for `target_os = "android"`, so the root daemon can
> keep its WireGuard UDP socket outside the policy-routing tunnel table (Android normally relies
> on `VpnService.protect()` instead). Patched via `[patch.crates-io]` in the workspace manifest.

