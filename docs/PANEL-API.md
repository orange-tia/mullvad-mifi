# Panel HTTP API

Base URL: `https://192.168.100.1:8443` (self-signed certificate). Every response is JSON.
All `/api/*` endpoints except `login`/`logout` require the `mvpanel` session cookie
(`HttpOnly`, `Secure`, 12 hours).

| Code | Meaning |
|---|---|
| 200 | ok |
| 401 | not authenticated / wrong credentials |
| 405 | method not allowed (use POST) |
| 502 | daemon rejected the request; `error` holds the gRPC message |

## Authentication

### `POST /api/login` — `{ "user": "admin", "pass": "admin" }`
Sets the session cookie. Ten failures in a row lock login for a minute. Default
credentials are `admin/admin` until `panel_auth` exists.

### `POST /api/logout`
Destroys the session.

### `POST /api/chpass` — `{ "curpass": "...", "user": "...", "newpass": "..." }`
Writes `/data/mullvad/panel_auth` as `user:pass`. Password ≥ 4 chars, no `:` or newlines.

## Status

### `GET /api/status`
```json
{
  "state": "connected",            // uninstalled | daemon-down | disconnected | connecting
                                   // | connected | disconnecting | error
  "lockdown": true, "autoconnect": true, "clients": true,
  "daemon": true, "installed": true,
  "account": "…", "loggedIn": true, "expiry": "2027-10-04",
  "location": { "country": "us", "city": "", "hostname": "" },   // what is selected
  "server":   { "country": "us", "city": "sea", "hostname": "us-sea-wg-406" }, // in use now
  "exit":     { "country": "USA", "city": "Seattle, WA", "hostname": "" },
  "exitIp": "…", "endpoint": "23.x.x.x:51820", "error": "", "version": "4.0.0"
}
```
Refreshed at most once per second (cached). `error` is the daemon's error cause
(`start_tunnel_error`, `auth_failed`, …).

### `GET /api/relays`
Array of countries → cities → servers, from the daemon's relay list (cached 10 min):
```json
[{ "name": "United States", "code": "us",
   "cities": [{ "name": "Seattle", "code": "sea",
                "relays": [{ "hostname": "us-sea-wg-406", "ip": "…", "provider": "…",
                             "owned": true, "active": true }] }] }]
```

## Tunnel

All POST bodies are JSON.

| Endpoint | Body | Effect |
|---|---|---|
| `POST /api/connect` | `{}` | connect |
| `POST /api/disconnect` | `{}` | disconnect |
| `POST /api/reconnect` | `{}` | disconnect + connect |
| `POST /api/relay` | `{"country":"us"}` · `{"country":"us","city":"sea"}` · `{"country":"us","city":"sea","hostname":"us-sea-wg-406"}` · `{}` | select location (`{}` = any) |
| `POST /api/autoconnect` | `{"on":true}` | daemon auto-connect |
| `POST /api/clients` | `{"on":true}` | route hotspot clients through the tunnel |
| `POST /api/lockdown` | `{"on":true}` | panel-enforced lockdown for clients |

## Account

| Endpoint | Body | Effect |
|---|---|---|
| `POST /api/account/login` | `{"number":"1234567890"}` | logs in (blocks until done, ≤ 120 s) |
| `POST /api/account/logout` | `{}` | logs out |

## Advanced options

### `POST /api/options` — `{}` reads, `{"key":"…","value":"…"}` writes

Read response / write response (returns the new state):
```json
{ "daita": false, "quantum": "on", "multihop": "auto", "entry": { "country": "", "city": "", "hostname": "" },
  "obfuscation": "auto", "ipv6": true, "mtu": 0 }
```

| `key` | `value` |
|---|---|
| `daita` | `on` / `off` |
| `quantum` | `on` / `off` (`auto` only until it is first changed — the daemon has no "back to auto" RPC) |
| `multihop` | `auto` / `on` / `off` |
| `entry_country` | ISO country code, `""` = automatic |
| `obfuscation` | `auto` / `off` / `wireguard_port` / `udp2tcp` / `shadowsocks` |
| `mtu` | `0` (auto) or `576`–`1420` |
| `ipv6` | `on` / `off` |

Each change makes the daemon reconnect if the tunnel is up.

## Static files

`/` (the app), `/login.html`, `/app.js`, `/app.css` are public; the app redirects to
`login.html` on its own when the API answers 401.

## Examples

```sh
C=/tmp/cj
curl -sk -c $C -X POST https://127.0.0.1:18443/api/login -H 'Content-Type: application/json' -d '{"user":"admin","pass":"admin"}'
curl -sk -b $C https://127.0.0.1:18443/api/status
curl -sk -b $C -X POST https://127.0.0.1:18443/api/relay -H 'Content-Type: application/json' -d '{"country":"nl"}'
curl -sk -b $C -X POST https://127.0.0.1:18443/api/options -H 'Content-Type: application/json' -d '{"key":"daita","value":"on"}'
```
