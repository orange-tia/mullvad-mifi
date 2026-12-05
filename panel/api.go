package main

// JSON API over the daemon's gRPC management interface + panel auth.
// Panel password defaults to admin/admin and is stored in /data/mullvad/panel_auth.

import (
	"crypto/rand"
	"encoding/hex"
	"io/ioutil"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	sessions   = map[string]time.Time{}
	authMu     sync.Mutex
	failStreak int
)

func creds() (string, string) {
	b, err := ioutil.ReadFile(panelAuthF)
	if err != nil {
		return "admin", "admin"
	}
	parts := strings.SplitN(strings.TrimSpace(string(b)), ":", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "admin", "admin"
	}
	return parts[0], parts[1]
}

func authOK(r *http.Request) bool {
	c, err := r.Cookie("mvpanel")
	if err != nil {
		return false
	}
	authMu.Lock()
	defer authMu.Unlock()
	exp, ok := sessions[c.Value]
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		delete(sessions, c.Value)
		return false
	}
	return true
}

// body returns the JSON request body as strings (bools/numbers are stringified).
func body(r *http.Request) map[string]string {
	var raw map[string]interface{}
	m := map[string]string{}
	if !readJSON(r, &raw) {
		return m
	}
	for k, v := range raw {
		switch x := v.(type) {
		case string:
			m[k] = x
		case bool:
			if x {
				m[k] = "true"
			}
		case float64:
			m[k] = strconv.FormatFloat(x, 'f', -1, 64)
		}
	}
	return m
}

var reNumber = regexp.MustCompile(`^\d{8,20}$`)

// POST /api/login {user,pass}
func apiLogin(w http.ResponseWriter, r *http.Request) {
	in := body(r)
	u, p := creds()
	authMu.Lock()
	if failStreak >= 10 {
		authMu.Unlock()
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Too many attempts, wait a minute"})
		return
	}
	if in["user"] != u || in["pass"] != p {
		failStreak++
		authMu.Unlock()
		time.Sleep(time.Duration(failStreak) * 400 * time.Millisecond)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Wrong username or password"})
		return
	}
	failStreak = 0
	tok := make([]byte, 24)
	rand.Read(tok)
	token := hex.EncodeToString(tok)
	sessions[token] = time.Now().Add(12 * time.Hour)
	authMu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: "mvpanel", Value: token, Path: "/", HttpOnly: true, Secure: true, MaxAge: 43200})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// POST /api/logout
func apiLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie("mvpanel"); err == nil {
		authMu.Lock()
		delete(sessions, c.Value)
		authMu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: "mvpanel", Value: "", Path: "/", MaxAge: -1})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// POST /api/chpass {curpass,user,newpass} — in is the already-parsed body
func apiChpass(w http.ResponseWriter, in map[string]string) {
	_, p := creds()
	if in["curpass"] != p {
		writeJSON(w, 403, map[string]string{"error": "Current password is wrong"})
		return
	}
	u, np := strings.TrimSpace(in["user"]), in["newpass"]
	if len(u) < 1 || len(np) < 4 || strings.ContainsAny(u+np, ":\r\n") {
		writeJSON(w, 400, map[string]string{"error": "Username must be non-empty, password 4+ chars, no ':' or newlines"})
		return
	}
	if err := ioutil.WriteFile(panelAuthF, []byte(u+":"+np), 0600); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func do(w http.ResponseWriter, err error) {
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": err.Error()})
		return
	}
	stMu.Lock()
	stAt = time.Time{}
	stMu.Unlock()
	writeJSON(w, 200, getStatus())
}

// /api/* — all endpoints require a session (see serve()).
func apiHandler(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/status":
		if r.Method != "GET" && r.Method != "POST" {
			break
		}
		writeJSON(w, 200, getStatus())
		return
	case "/api/relays":
		cs := relayList()
		if cs == nil {
			writeJSON(w, 502, map[string]string{"error": "daemon not available"})
			return
		}
		writeJSON(w, 200, cs)
		return
	}
	if r.Method != "POST" {
		writeJSON(w, 405, map[string]string{"error": "POST required"})
		return
	}
	in := body(r)
	switch r.URL.Path {
	case "/api/connect":
		do(w, rpcConnectTunnel())
	case "/api/disconnect":
		do(w, rpcDisconnect())
	case "/api/reconnect":
		if err := rpcDisconnect(); err != nil {
			do(w, err)
			return
		}
		do(w, rpcConnectTunnel())
	case "/api/relay":
		l := Loc{Country: strings.ToLower(in["country"]), City: in["city"], Hostname: in["hostname"]}
		if l.Country == "" {
			do(w, rpcSetRelayAny())
			return
		}
		do(w, rpcSetRelay(l))
	case "/api/lockdown": // panel-enforced kill switch for Wi-Fi clients
		flagSet(lockdownF, in["on"] == "true" || in["on"] == "1" || in["on"] == "on")
		syncRouting()
		do(w, nil)
	case "/api/autoconnect":
		do(w, rpcSetAutoConnect(in["on"] == "true" || in["on"] == "1" || in["on"] == "on"))
	case "/api/account/login":
		n := strings.TrimSpace(in["number"])
		if !reNumber.MatchString(n) {
			writeJSON(w, 400, map[string]string{"error": "Account number must be 8-20 digits"})
			return
		}
		do(w, rpcLogin(n))
	case "/api/account/logout":
		do(w, rpcLogout())
	case "/api/options": // DAITA, quantum resistance, multihop, obfuscation, IPv6, MTU
		if in["key"] == "" { // no key: read current options (body is parsed above)
			o, err := rpcOptions()
			if err != nil {
				writeJSON(w, 502, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, 200, o)
			return
		}
		o, err := setOption(in["key"], in["value"])
		if err != nil {
			writeJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, o)
	case "/api/chpass": // change panel user/password (writes its own response)
		apiChpass(w, in)
	case "/api/clients": // route WiFi clients through the tunnel
		flagSet(clientsF, in["on"] == "true" || in["on"] == "1" || in["on"] == "on")
		syncRouting()
		do(w, nil)
	default:
		writeJSON(w, 404, map[string]string{"error": "unknown endpoint"})
		return
	}
}
