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

// clientRulePrio returns netd's priority for the LAN minus one.
func clientRulePrio() int {
	prio := 80
	for _, ln := range strings.Split(shOK("ip", "rule", "show"), "\n") {
		ln = strings.TrimSpace(ln)
		if strings.Contains(ln, "from "+lanSubnet) && !strings.Contains(ln, routeTable) {
			// priorities print as "96:" — strip the trailing colon before Atoi
			if p, err := strconv.Atoi(strings.TrimSuffix(strings.Fields(ln)[0], ":")); err == nil && p-1 > 0 {
				prio = p - 1
			}
		}
	}
	return prio
}

func rulePresent() bool {
	return strings.Contains(shOK("ip", "rule", "show"), "lookup "+routeTable)
}

func addClientRule() {
	if !rulePresent() {
		shOK("ip", "rule", "add", "from", lanSubnet, "lookup", routeTable, "priority", strconv.Itoa(clientRulePrio()))
	}
	shOK("ip", "route", "replace", lanSubnet, "dev", lanIface(), "table", routeTable)
	shOK("ip", "route", "replace", "blackhole", "default", "table", routeTable, "metric", "2000")
}

func delClientRule() {
	for i := 0; i < 5 && rulePresent(); i++ {
		shOK("ip", "rule", "del", "from", lanSubnet, "lookup", routeTable)
	}
	shOK("ip", "route", "flush", "table", routeTable)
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
		delClientRule()
		return
	}
	if curTun != "" && curTun != tun {
		delTunRules(curTun)
		curTun = ""
	}
	addClientRule()
	if tun != "" {
		addTunRules(tun)
		curTun = tun
	}
}
