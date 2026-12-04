package main

// HTTPS server: JSON API + static files from resources/html/. Listens on :8443 on every
// interface (LAN + loopback, so `adb forward` works). Self-signed cert is generated on
// first boot into /data/mullvad/tls/.

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io/ioutil"
	"math/big"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

func tlsCert() (tls.Certificate, error) {
	os.MkdirAll(tlsDir, 0700)
	certP, keyP := tlsDir+"/cert.pem", tlsDir+"/key.pem"
	if c, err := tls.LoadX509KeyPair(certP, keyP); err == nil {
		return c, nil
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	tmpl := x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IPAddresses:           []net.IP{net.ParseIP("192.168.100.1"), net.ParseIP("127.0.0.1")},
		DNSNames:              []string{"mifi.local"},
		Subject:               pkix.Name{CommonName: "MiFi VPN Panel"},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return tls.Certificate{}, err
	}
	kd, _ := x509.MarshalECPrivateKey(priv)
	ioutil.WriteFile(certP, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0644)
	ioutil.WriteFile(keyP, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd}), 0600)
	return tls.X509KeyPair(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd}))
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if r.URL.Path != "/" && r.URL.Path != "/login.html" && !strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "max-age=300")
		}
		h.ServeHTTP(w, r)
	})
}

// watchdog: keep the daemon up, reconcile client routing, drive the LEDs.
//
//	green solid  = tunnel connected
//	red solid    = lockdown firewall is blocking
//	red blinking = trying to connect / connection error
//	off          = disconnected
func watchdog() {
	on := false
	for {
		feedEntropy()
		ensureDaemon()
		syncRouting()
		st := getStatus()
		switch {
		case st.State == "connected":
			ledSet(ledGreen, true)
			ledSet(ledRed, false)
			time.Sleep(2 * time.Second)
			continue
		case st.Lockdown:
			ledSet(ledGreen, false)
			ledSet(ledRed, true)
			time.Sleep(2 * time.Second)
			continue
		case st.State == "connecting" || st.State == "error":
			ledSet(ledGreen, false)
			on = !on
			ledSet(ledRed, on)
			time.Sleep(700 * time.Millisecond)
			continue
		}
		ledSet(ledGreen, false)
		ledSet(ledRed, false)
		time.Sleep(2 * time.Second)
	}
}

func serve() {
	for _, d := range []string{binDir, resDir, htmlDir, runDir, tlsDir, base + "/settings", base + "/cache", base + "/logs"} {
		os.MkdirAll(d, 0755)
	}
	go watchdog()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/login", apiLogin)
	mux.HandleFunc("/api/logout", apiLogout)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		if !authOK(r) {
			writeJSON(w, 401, map[string]string{"error": "not authenticated"})
			return
		}
		apiHandler(w, r)
	})
	files := http.FileServer(http.Dir(htmlDir))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			// served directly: http.FileServer would redirect /index.html -> ./ and loop
			http.ServeFile(w, r, htmlDir+"/index.html")
			return
		}
		files.ServeHTTP(w, r)
	})

	cert, err := tlsCert()
	if err != nil {
		return // no persistent logging on the device (no-log policy)
	}
	ln, err := net.Listen("tcp", listenTLS)
	if err != nil {
		return
	}
	srv := &http.Server{
		Handler:           securityHeaders(mux),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
	srv.Serve(tls.NewListener(ln, &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
		CipherSuites: []uint16{
			tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
			tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305,
		},
	}))
}
