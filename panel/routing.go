package main

// WiFi-client routing. Clients live on 192.168.100.0/24 (bridge1); netd pins their
// traffic to the cellular table with a per-registration priority that CHANGES, so
// our rule takes the slot right before it and sends them to table 1051 instead:
//
//	clients ON + tunnel up  -> default dev <tun>   (blackhole beneath = kill switch)
//	clients ON + lockdown   -> blackhole           (no leak)
//	otherwise               -> no rule, direct cellular
//
// The daemon's own routing (fwmark based) is left untouched.

import (
	"strconv"
	"strings"
	"sync"
)

var rtMu sync.Mutex

func lanIface() string {
	for _, ln := range strings.Split(shOK("ip", "route", "show"), "\n") {
		if strings.Contains(ln, lanSubnet) {
			f := strings.Fields(ln)
			for i, x := range f {
				if x == "dev" && i+1 < len(f) {
					return f[i+1]
				}
			}
		}
	}
	return "bridge1"
}

// tunIface returns the Mullvad TUN interface name, or "" when no tunnel is up.
func tunIface() string {
	for _, ln := range strings.Split(shOK("ip", "link", "show"), "\n") {
		f := strings.Fields(ln)
		if len(f) > 1 && strings.HasSuffix(f[0], ":") {
			n := strings.TrimSuffix(f[1], ":")
			if strings.HasPrefix(n, "tun") {
				return n
			}
		}
	}
	return ""
}

type ipRule struct {
	prio int
	text string
}

func parseRules() []ipRule {
	var out []ipRule
	for _, ln := range strings.Split(shOK("ip", "rule", "show"), "\n") {
		f := strings.Fields(strings.TrimSpace(ln))
		if len(f) < 2 {
			continue
		}
		p, err := strconv.Atoi(strings.TrimSuffix(f[0], ":"))
		if err != nil {
			continue
		}
		out = append(out, ipRule{p, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ln), f[0]))})
	}
	return out
}

// Rule priorities on this device (lowest number wins):
//
//	77: from all lookup main                              <- Android netd
//	78: not fwmark 0x6d6f6c65 lookup <tunnel table>       <- mullvad-daemon
//	79: from 192.168.100.0/24 lookup 60                   <- netd, RENUMBERS on every registration
//	80: from 192.168.100.0/24 lookup 1051                 <- this panel
//
// netd's priorities change without notice, so every rule we own is re-checked each
// cycle and moved if it no longer sits where it must.

const (
	tunnelMark  = "0x6d6f6c65"
	tunnelTable = "1836018789"
)

// prioOf returns the priority of the first rule whose text contains needle, or -1.
func prioOf(rules []ipRule, needle string) int {
	for _, r := range rules {
		if strings.Contains(r.text, needle) {
			return r.prio
		}
	}
	return -1
}

// clientRulePrio returns the slot one above netd's LAN rule (netd's rule must stay BELOW ours).
func clientRulePrio(rules []ipRule) int {
	for _, r := range rules {
		if strings.Contains(r.text, "from "+lanSubnet) && !strings.Contains(r.text, "lookup "+routeTable) {
			if r.prio-1 > 0 {
				return r.prio - 1
			}
		}
	}
	return 80
}

// ensureClientRule keeps "from LAN lookup 1051" directly above netd's own LAN rule.
func ensureClientRule() {
	rules := parseRules()
	mine := prioOf(rules, "lookup "+routeTable)
	want := clientRulePrio(rules)
	if mine == want {
		return
	}
	if mine >= 0 {
		shOK("ip", "rule", "del", "priority", strconv.Itoa(mine))
	}
	shOK("ip", "rule", "add", "from", lanSubnet, "lookup", routeTable, "priority", strconv.Itoa(want))
	shOK("ip", "route", "replace", lanSubnet, "dev", lanIface(), "table", routeTable)
	shOK("ip", "route", "replace", "blackhole", "default", "table", routeTable, "metric", "2000")
}

func delClientRule() {
	if p := prioOf(parseRules(), "lookup "+routeTable); p >= 0 {
		shOK("ip", "rule", "del", "priority", strconv.Itoa(p))
	}
	shOK("ip", "route", "flush", "table", routeTable)
}

// ensureHostRule puts the daemon's own tunnel rule in front of Android's generic
// "lookup main", so the router's traffic uses the tunnel table like it does on desktop
// Linux. Sockets carrying the tunnel fwmark (the WireGuard UDP socket) stay on main.
var (
	hostRulePrio = -1 // priority of the rule we added (the daemon has its own copy)
	lanRulePrio  = -1 // "to LAN lookup main" — keeps replies to hotspot clients off the tunnel
)

func delHostRule() {
	if lanRulePrio >= 0 {
		shOK("ip", "rule", "del", "priority", strconv.Itoa(lanRulePrio))
		lanRulePrio = -1
	}
	if hostRulePrio >= 0 {
		shOK("ip", "rule", "del", "priority", strconv.Itoa(hostRulePrio))
		hostRulePrio = -1
	}
}

func ensureHostRule() {
	needle := "fwmark " + tunnelMark + " lookup " + tunnelTable
	rules := parseRules()
	mainPrio := prioOf(rules, "from all lookup main")
	hostPrio := hostRulePrio
	if hostPrio >= 0 && prioOf(rules, needle) != hostPrio {
		hostPrio = -1 // ours vanished (daemon reset the rules)
	}
	if mainPrio < 1 {
		return
	}
	want := mainPrio - 1
	if want < 1 {
		return
	}
	if hostPrio == want {
		return
	}
	if hostPrio >= 0 {
		shOK("ip", "rule", "del", "priority", strconv.Itoa(hostPrio))
		hostRulePrio = -1
	}
	shOK("ip", "rule", "add", "priority", strconv.Itoa(want), "not", "from", "all", "fwmark", tunnelMark, "lookup", tunnelTable)
	hostRulePrio = want
	// The daemon's table only knows "default via tunX"; without this the router would
	// send packets TO hotspot clients (DNS replies, panel responses) into the tunnel.
	if want-1 >= 1 && lanRulePrio != want-1 {
		delLan := lanRulePrio
		lanRulePrio = -1
		if delLan >= 0 {
			shOK("ip", "rule", "del", "priority", strconv.Itoa(delLan))
		}
		shOK("ip", "rule", "add", "priority", strconv.Itoa(want-1), "to", lanSubnet, "lookup", "main")
		lanRulePrio = want - 1
	}
}

func addTunRules(tun string) {
	lan := lanIface()
	shOK("ip", "route", "replace", "default", "dev", tun, "table", routeTable, "metric", "10")
	// NAT for WiFi clients
	shOK("iptables", "-t", "nat", "-D", "POSTROUTING", "-s", lanSubnet, "-o", tun, "-j", "MASQUERADE")
	shOK("iptables", "-t", "nat", "-A", "POSTROUTING", "-s", lanSubnet, "-o", tun, "-j", "MASQUERADE")
	// netd sets the FORWARD policy to DROP: allow client <-> tunnel explicitly, on top
	for _, a := range [][]string{
		{"-i", lan, "-o", tun, "-j", "ACCEPT"},
		{"-i", tun, "-o", lan, "-m", "state", "--state", "RELATED,ESTABLISHED", "-j", "ACCEPT"},
	} {
		shOK(append([]string{"iptables", "-D", "FORWARD"}, a...)...)
		shOK(append([]string{"iptables", "-I", "FORWARD", "1"}, a...)...)
	}
	// MSS clamp: client segments (MSS 1460) exceed the tunnel MTU
	for _, a := range [][]string{
		{"-i", lan, "-o", tun, "-p", "tcp", "--tcp-flags", "SYN,RST", "SYN", "-j", "TCPMSS", "--clamp-mss-to-pmtu"},
		{"-i", tun, "-o", lan, "-p", "tcp", "--tcp-flags", "SYN,RST", "SYN", "-j", "TCPMSS", "--clamp-mss-to-pmtu"},
	} {
		shOK(append([]string{"iptables", "-t", "mangle", "-D", "FORWARD"}, a...)...)
		shOK(append([]string{"iptables", "-t", "mangle", "-I", "FORWARD", "1"}, a...)...)
	}
	// client DNS through the tunnel (dnsmasq upstream stays on carrier).
	// DNAT deletes MUST repeat the full rule spec — iptables 1.4.11 rejects bare deletes.
	for _, p := range []string{"udp", "tcp"} {
		d := []string{"-s", lanSubnet, "-p", p, "--dport", "53", "-j", "DNAT", "--to-destination", mullvadDNS}
		shOK(append([]string{"iptables", "-t", "nat", "-D", "PREROUTING"}, d...)...)
		shOK(append([]string{"iptables", "-t", "nat", "-I", "PREROUTING", "1"}, d...)...)
	}
}

func delTunRules(tun string) {
	lan := lanIface()
	shOK("ip", "route", "del", "default", "dev", tun, "table", routeTable)
	shOK("iptables", "-t", "nat", "-D", "POSTROUTING", "-s", lanSubnet, "-o", tun, "-j", "MASQUERADE")
	shOK("iptables", "-D", "FORWARD", "-i", lan, "-o", tun, "-j", "ACCEPT")
	shOK("iptables", "-D", "FORWARD", "-i", tun, "-o", lan, "-m", "state", "--state", "RELATED,ESTABLISHED", "-j", "ACCEPT")
	shOK("iptables", "-t", "mangle", "-D", "FORWARD", "-i", lan, "-o", tun, "-p", "tcp", "--tcp-flags", "SYN,RST", "SYN", "-j", "TCPMSS", "--clamp-mss-to-pmtu")
	shOK("iptables", "-t", "mangle", "-D", "FORWARD", "-i", tun, "-o", lan, "-p", "tcp", "--tcp-flags", "SYN,RST", "SYN", "-j", "TCPMSS", "--clamp-mss-to-pmtu")
	for _, p := range []string{"udp", "tcp"} {
		shOK("iptables", "-t", "nat", "-D", "PREROUTING", "-s", lanSubnet, "-p", p, "--dport", "53", "-j", "DNAT", "--to-destination", mullvadDNS)
	}
}

var curTun string // tunnel interface our iptables rules reference

func syncRouting() {
	rtMu.Lock()
	defer rtMu.Unlock()
	st := getStatus()
	tun := tunIface()
	keep := clientsEnabled() && (tun != "" || (st.Lockdown && st.Daemon))
	if !keep {
		if curTun != "" {
			delTunRules(curTun)
			curTun = ""
		}
		delHostRule()
		delClientRule()
		return
	}
	if curTun != "" && curTun != tun {
		delTunRules(curTun)
		curTun = ""
	}
	if tun == "" {
		delHostRule() // the daemon flushes its table on disconnect; our copy must not linger
	}
	ensureClientRule()
	if tun != "" {
		ensureHostRule()
		addTunRules(tun)
		curTun = tun
	}
}
