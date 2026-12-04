// wgpanel v4 — Mullvad VPN panel for the T-ELEK MiFi (MSM8916, Android 4.4, rooted).
// Go is ONLY a JSON API + static file server (resources/html/*). It supervises the
// official mullvad-daemon, drives the hardware LEDs, routes WiFi clients through the
// tunnel and serves the UI over HTTPS with user/pass auth.
// No-log policy: nothing is logged; only functional state is stored (settings, cert,
// panel_auth, flags) under /data/mullvad.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/ioutil"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	version = "4.0.0"

	base       = "/data/mullvad"
	binDir     = base + "/bin"
	mvCli      = binDir + "/mullvad-cli"
	mvDaemon   = binDir + "/mullvad-daemon"
	resDir     = base + "/resources"
	htmlDir    = resDir + "/html"
	runDir     = base + "/run"
	tlsDir     = base + "/tls"
	sockPath   = runDir + "/mullvad-rpc.sock"
	pidFile    = runDir + "/daemon.pid"
	panelAuthF = base + "/panel_auth"
	clientsF   = base + "/clients_enabled"
	lockdownF  = base + "/lockdown" // panel-enforced: the daemon has no firewall on this build
	ledGreen   = "/sys/class/leds/4g_1/brightness"
	ledRed     = "/sys/class/leds/4g_2/brightness"
	lanSubnet  = "192.168.100.0/24"
	routeTable = "1051"
	mullvadDNS = "10.64.0.1"
	listenTLS  = ":8443"
)

var (
	ledMu sync.Mutex
	cliMu sync.Mutex
)

func main() {
	mode := "serve"
	if len(os.Args) > 2 && os.Args[1] == "-action" {
		mode = os.Args[2]
	}
	switch mode {
	case "serve":
		serve()
	case "status":
		fmt.Print(mvCliOut("status"))
	case "connect":
		fmt.Print(mvCliRun("connect"))
	case "disconnect":
		fmt.Print(mvCliRun("disconnect"))
	}
}

// ---------- mullvad-cli helpers ----------

func mvEnv() []string {
	return append(os.Environ(),
		"MULLVAD_SETTINGS_DIR="+base+"/settings",
		"MULLVAD_CACHE_DIR="+base+"/cache",
		"MULLVAD_LOG_DIR="+base+"/logs",
		"MULLVAD_RESOURCE_DIR="+resDir,
		"MULLVAD_RPC_SOCKET_PATH="+sockPath,
		// KitKat libc lacks signal/sigemptyset/epoll_create1/[send|recv]mmsg/dl_iterate_phdr
		"LD_PRELOAD="+binDir+"/libkkshim.so",
	)
}

func cliAvailable() bool {
	_, e1 := os.Stat(mvCli)
	_, e2 := os.Stat(mvDaemon)
	return e1 == nil && e2 == nil
}

// mvCliOut runs the CLI and returns combined output (errors appended as text).
func mvCliOut(args ...string) string {
	cliMu.Lock()
	defer cliMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, mvCli, args...)
	cmd.Env = mvEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out) + " [err: " + err.Error() + "]"
	}
	return string(out)
}

// mvCliRun runs a CLI command and returns trimmed output.
func mvCliRun(args ...string) string {
	return strings.TrimSpace(mvCliOut(args...))
}

func shOK(args ...string) string {
	out, _ := exec.Command(args[0], args[1:]...).CombinedOutput()
	return string(out)
}

// ---------- LED ----------

func ledSet(path string, on bool) {
	ledMu.Lock()
	defer ledMu.Unlock()
	v := "0"
	if on {
		v = "255"
	}
	ioutil.WriteFile(path, []byte(v), 0644)
}

// ---------- daemon supervision ----------

func daemonPID() int {
	b, err := ioutil.ReadFile(pidFile)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0
	}
	if _, err := os.Stat("/proc/" + strconv.Itoa(pid) + "/cmdline"); err != nil {
		return 0
	}
	return pid
}

func daemonRunning() bool {
	if daemonPID() == 0 {
		return false
	}
	_, err := os.Stat(sockPath)
	return err == nil
}

// mkdev creates /dev/net/tun (char 10:200); the ramdisk has no mknod applet.
func mkdev() {
	if _, err := os.Stat("/dev/net/tun"); err == nil {
		return
	}
	os.MkdirAll("/dev/net", 0755)
	syscall.Mknod("/dev/net/tun", syscall.S_IFCHR|0600, 10<<8|200)
}

func startDaemon() error {
	mkdev()
	if !cliAvailable() {
		return errors.New("mullvad binaries not installed")
	}
	os.Remove(sockPath)
	cmd := exec.Command(mvDaemon) // stdout/stderr discarded: no-log policy
	cmd.Env = mvEnv()
	if err := cmd.Start(); err != nil {
		return err
	}
	ioutil.WriteFile(pidFile, []byte(strconv.Itoa(cmd.Process.Pid)), 0666)
	go cmd.Wait() // reap
	for i := 0; i < 75; i++ {
		if _, err := os.Stat(sockPath); err == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("rpc socket never appeared")
}

func ensureDaemon() {
	if daemonRunning() {
		return
	}
	startDaemon()
}

// ---------- state flags ----------

func flagGet(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func flagSet(path string, on bool) {
	if on {
		ioutil.WriteFile(path, []byte("1"), 0666)
	} else {
		os.Remove(path)
	}
}

func clientsEnabled() bool { return flagGet(clientsF) }
func lockdownOn() bool     { return flagGet(lockdownF) }

// ---------- cached status / relays ----------

var (
	stMu    sync.Mutex
	stCache Status
	stAt    time.Time
)

// getStatus returns a cached status (refreshed at most once per second).
func getStatus() Status {
	stMu.Lock()
	if time.Since(stAt) < time.Second {
		s := stCache
		stMu.Unlock()
		return s
	}
	stMu.Unlock()
	s := rpcStatus()
	stMu.Lock()
	stCache, stAt = s, time.Now()
	stMu.Unlock()
	return s
}

var (
	rlMu    sync.Mutex
	rlCache []Country
	rlAt    time.Time
)

func relayList() []Country {
	rlMu.Lock()
	defer rlMu.Unlock()
	if time.Since(rlAt) < 10*time.Minute && rlCache != nil {
		return rlCache
	}
	cs, err := rpcRelays()
	if err == nil && len(cs) > 0 {
		rlCache, rlAt = cs, time.Now()
	}
	return cs
}

// ---------- misc ----------

func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v interface{}) bool {
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096)).Decode(v) == nil
}

// ---------- entropy ----------
//
// This kernel returns short reads from /dev/urandom once the nonblocking pool is
// drained, and KitKat libc then stalls the daemon. Feed the pool: 4 KiB per round
// derived from the panel binary, process tables and the clock.

func entropyAvail() int {
	b, err := ioutil.ReadFile("/proc/sys/kernel/random/entropy_avail")
	if err != nil {
		return 4096
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return n
}

func feedEntropy() {
	if entropyAvail() >= 400 {
		return
	}
	self, _ := exec.LookPath(os.Args[0])
	bin, _ := ioutil.ReadFile(self)
	if len(bin) > 256<<10 {
		bin = bin[:256<<10]
	}
	procs, _ := ioutil.ReadFile("/proc/self/stat")
	uptime, _ := ioutil.ReadFile("/proc/uptime")
	f, err := os.OpenFile("/dev/random", os.O_WRONLY, 0)
	if err != nil {
		return
	}
	defer f.Close()
	seed := append(append([]byte{}, bin...), procs...)
	seed = append(seed, uptime...)
	for i := 0; i < 20 && entropyAvail() < 400; i++ {
		buf := make([]byte, 0, 4096)
		n := time.Now().UnixNano()
		state := sha256.Sum256(append(seed, []byte(strconv.FormatInt(n, 10))...))
		for len(buf) < 4096 {
			state = sha256.Sum256(append(state[:], seed[i*97:i*97+64]...))
			buf = append(buf, state[:]...)
		}
		f.Write(buf)
		time.Sleep(50 * time.Millisecond)
	}
}
