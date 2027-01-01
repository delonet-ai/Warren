package routing

import (
	"bufio"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	crand "crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The W1 lab and the clean bundle builder run this in a network=none container. Ordinary
// go test does not launch an engine, bind a socket or require Docker.
func TestEngineGenerated(t *testing.T) {
	if os.Getenv("WARREN_ENGINE_LAB") != "1" {
		t.Skip("изолированная проверка: python3 tools/mihomo-lab/check-core.py")
	}
	if _, e := os.Stat("/inputs/mihomo"); e != nil {
		t.Fatal("требуется контейнер лаборатории")
	}
	if _, e := os.Stat("/.dockerenv"); e != nil {
		t.Fatal("требуется Docker-контейнер")
	}
	status, e := os.ReadFile("/proc/self/status")
	if e != nil || !strings.Contains(string(status), "CapEff:\t0000000000000000") {
		t.Fatal("требуется cap-drop=ALL")
	}
	split := os.Getenv("WARREN_SPLIT_LAB") == "1"
	home := split && os.Getenv("WARREN_HOME_LAB") == "1"
	single := split && !home && os.Getenv("WARREN_SINGLE_LAB") == "1"
	priorityGroup := ""
	wantVersion := EngineVersion
	if split {
		wantVersion = "v1.19.34-warren.2"
	}
	version, err := exec.Command("/inputs/mihomo", "-v").CombinedOutput()
	if err != nil || !strings.Contains(string(version), " "+wantVersion+" ") {
		t.Fatal("версия движка не совпадает с контрактом компилятора")
	}
	routes, e := os.ReadFile("/proc/net/route")
	if e != nil || len(strings.Split(strings.TrimSpace(string(routes)), "\n")) != 1 {
		t.Fatal("нужен network=none без маршрутов")
	}
	key, e := ecdh.X25519().GenerateKey(crand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	certKey, e := ecdsa.GenerateKey(elliptic.P256(), crand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"origin.example.test", "bank.example.test", "blocked.example.test", "other.example.test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, e := x509.CreateCertificate(crand.Reader, template, template, &certKey.PublicKey, certKey)
	if e != nil {
		t.Fatal(e)
	}
	tlsTarget := &http.Server{TLSConfig: &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: certKey}}, MinVersion: tls.VersionTLS13, CurvePreferences: []tls.CurveID{tls.X25519}}, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })}
	ln, e := net.Listen("tcp", "127.0.0.1:18443")
	if e != nil {
		t.Fatal(e)
	}
	go tlsTarget.ServeTLS(ln, "", "")
	t.Cleanup(func() { _ = tlsTarget.Close() })
	general := labProxy(t, "18081", "general")
	priority := labProxy(t, "18082", "priority")
	var directHits atomic.Int64
	origin := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(204)
			return
		}
		directHits.Add(1)
		fmt.Fprint(w, "direct")
	})}
	ln, e = net.Listen("tcp", "127.0.0.1:18083")
	if e != nil {
		t.Fatal(e)
	}
	go origin.Serve(ln)
	t.Cleanup(func() { _ = origin.Close() })
	labDNS(t)
	xrayHome := t.TempDir()
	inbounds := []any{}
	outbounds := []any{}
	xrRules := []any{}
	for i, name := range []string{"general", "priority"} {
		flow := "xtls-rprx-vision"
		if home && name == "general" {
			flow = ""
		}
		inbounds = append(inbounds, object("tag", name, "listen", "127.0.0.1", "port", 18444+i, "protocol", "vless", "settings", object("decryption", "none", "clients", []any{object("id", "deadc0de-1234-4234-8234-123456789abc", "flow", flow)}), "streamSettings", object("network", "tcp", "security", "reality", "realitySettings", object("target", "127.0.0.1:18443", "serverNames", []string{"origin.example.test"}, "privateKey", base64.RawURLEncoding.EncodeToString(key.Bytes()), "shortIds", []string{"0123456789abcdef"}))))
		outbounds = append(outbounds, object("tag", name, "protocol", "http", "settings", object("servers", []any{object("address", "127.0.0.1", "port", 18081+i)})))
		xrRules = append(xrRules, object("type", "field", "inboundTag", []string{name}, "outboundTag", name))
	}
	xrayConfig := filepath.Join(xrayHome, "xray.json")
	if e = os.WriteFile(xrayConfig, pretty(object("log", object("loglevel", "warning"), "inbounds", inbounds, "outbounds", outbounds, "routing", object("rules", xrRules))), 0600); e != nil {
		t.Fatal(e)
	}
	labStart(t, "/inputs/xray", []string{"run", "-config", xrayConfig}, filepath.Join(xrayHome, "xray.log"))
	var m Model
	var lists string
	if split {
		base := "/examples/split"
		if home {
			base = "/examples/home"
			priorityGroup = "aitools"
		}
		m, e = ReadModel(base + "/routing.json")
		if e != nil {
			t.Fatal(e)
		}
		lists = base + "/lists"
		if home {
			rule(&m, "device").SourceCIDRs = []string{"127.0.0.1/32"}
		}
	} else {
		p, _, dir := fixture(t)
		m, lists = clone(p.model), dir
	}
	m.Settings.ManagedSources = []string{"127.0.0.0/8"}
	if home {
		m.Settings.ManagedSources = []string{"127.0.0.1/32", "127.0.0.2/32", "127.0.0.3/32", "127.0.0.4/32"}
		m.Settings.Devices = []DeviceAccess{
			{Source: "127.0.0.2/32", Mode: "custom", Groups: []string{"general"}},
			{Source: "127.0.0.3/32", Mode: "custom", Groups: []string{"aitools"}, Exclude: true},
			{Source: "127.0.0.4/32", Mode: "custom", Groups: []string{"general", "aitools"}},
		}
	}
	m.Settings.DNS = DNS{[]string{"127.0.0.1"}, []string{"127.0.0.1"}}
	for i := range m.Endpoints {
		ep := &m.Endpoints[i]
		ep.Server = "127.0.0.1"
		ep.Port = 18444
		if ep.CredentialRef == "lab-ai" {
			ep.Port = 18445
		}
	}
	for i := range m.Groups {
		if m.Groups[i].Mode == "urltest" {
			m.Groups[i].ProbeURL = "http://127.0.0.1:18083/health"
		}
	}
	creds := map[string]Credential{}
	short := "0123456789abcdef"
	for _, ep := range m.Endpoints {
		creds[ep.CredentialRef] = Credential{1, "deadc0de-1234-4234-8234-123456789abc", "origin.example.test", base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()), &short, "chrome", "xtls-rprx-vision", "xudp"}
	}
	if home {
		main := creds["lab-main"]
		main.Flow = "none"
		creds["lab-main"] = main
		lists = extendedDomainLists(t, &m, lists, "aitools")
		// Two synthetic copies compete for one name. Block/direct stay
		// above both, even with a device-wide rule enabled.
		for i, group := range []string{"aitools", "general"} {
			id := "selection-" + group
			values := "youtube.com\nbank.example.test\nblocked.example.test\n"
			if i == 1 {
				values = "youtube.com\nyoutu.be\n"
			}
			if e = os.WriteFile(filepath.Join(lists, id+".txt"), []byte(values), 0600); e != nil {
				t.Fatal(e)
			}
			m.Lists = append(m.Lists, List{id, "user", "domain-suffix", id + ".txt"})
			m.Rules = append(m.Rules, Rule{ID: id, Owner: "user", Phase: "override", Order: number(i), OverrideOf: new("proxy"), ListRef: id, Action: "route", GroupRef: group})
		}
		m.SyncSelectionSchema()
		// The synthetic corporate selector starts on REJECT. No Cisco service,
		// credentials or external DNS is present in this container.
		m.Settings.ManagedSources = append(m.Settings.ManagedSources, "192.168.9.9/32")
		m.Settings.Devices = append(m.Settings.Devices, DeviceAccess{Source: "172.27.86.2/32", Peer: strings.Repeat("a", 64), Mode: "custom", Groups: []string{"general", "aitools"}, ViVPN: "work"})
		m.Groups = append(m.Groups, Group{ID: "work", Owner: "user", Mode: "vivpn", Members: []string{}, OnUnavailable: "block", ViVPN: &ViVPNPolicy{Clients: []string{"192.168.9.9"}, DNS: "10.1.1.1"}})
		if e = os.WriteFile(filepath.Join(lists, "work.txt"), []byte("work.example.test\n"), 0600); e != nil {
			t.Fatal(e)
		}
		m.Lists = append(m.Lists, List{ID: "work", Owner: "user", Kind: "domain-exact", PathRef: "work.txt"})
		m.Rules = append(m.Rules, Rule{ID: "work", Owner: "user", Phase: "priority", Order: number(400), ListRef: "work", Action: "route", GroupRef: "work"})
	}
	if !split {
		rule(&m, "ai").SourceCIDRs = []string{"127.0.0.1/32"}
		rule(&m, "device").SourceCIDRs = []string{"127.0.0.1/32", "127.0.0.2/32"}
		m.Lists = append(m.Lists, List{ID: "blocked-ip", Owner: "user", Kind: "ipv4-cidr", PathRef: "ips.txt"})
		m.Rules = append(m.Rules, Rule{ID: "blocked-net", Owner: "user", Phase: "block", Order: number(20), ListRef: "blocked-ip", SourceCIDRs: []string{"127.0.0.1/32", "127.0.0.2/32"}, Action: "block"})
		if e = os.WriteFile(filepath.Join(lists, "ips.txt"), []byte("203.0.113.7/24\n"), 0600); e != nil {
			t.Fatal(e)
		}
	}

	p := prepare(t, m, lists)
	var extra []string
	if single {
		extra = []string{"general"}
		p = p.WithGroupSettings([]GroupSettings{{ID: "general", Geo: &GeoPolicy{Main: true, Strategy: "priority", Candidates: []string{"exit-main"}}}})
	}
	if home {
		extra = []string{"work"}
	}
	_, files, e := renderEngine(p, creds, nil, "127.0.0.1", split, "", priorityGroup, true, extra...)
	if e != nil {
		t.Fatal(e)
	}
	bundle := filepath.Join(t.TempDir(), "candidate")
	if e = WriteBundle(bundle, files); e != nil {
		t.Fatal(e)
	}
	// First validate the exact compiler output. Then add only a loopback mixed
	// listener for path tests; no TProxy/capability or host firewall is involved.
	t.Run("generated-syntax", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		out, e := exec.CommandContext(ctx, "/inputs/mihomo", "-t", "-d", bundle, "-f", filepath.Join(bundle, "mihomo.yaml")).CombinedOutput()
		if e != nil {
			t.Fatalf("generated YAML rejected: %v %s", e, out)
		}
	})
	candidate := append(append([]byte{}, files["mihomo.yaml"]...), []byte("\"mixed-port\": 18080\n")...)
	if home {
		// Only the port changes for this loopback TLS fixture. The production
		// file has already passed the syntax check above.
		candidate = []byte(strings.ReplaceAll(string(candidate), `- "443"`, `- "18443"`))
		candidate, e = WithAWGRules(candidate, "general", priorityGroup, extra)
		if e != nil {
			t.Fatal(e)
		}
		candidate = append(candidate, ProbeListeners("general", priorityGroup)...)
	}
	if e = os.WriteFile(filepath.Join(bundle, "instrumented.yaml"), candidate, 0600); e != nil {
		t.Fatal(e)
	}
	labStart(t, "/inputs/mihomo", []string{"-d", bundle, "-f", filepath.Join(bundle, "instrumented.yaml")}, filepath.Join(bundle, "engine.log"))
	socket := filepath.Join(bundle, "run/controller.sock")
	ready := false
	for i := 0; i < 80; i++ {
		status, _, e := labAPI(socket, "GET", "/version", nil)
		if e == nil && status == 200 {
			ready = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !ready {
		b, _ := os.ReadFile(filepath.Join(bundle, "engine.log"))
		t.Fatalf("engine not ready: %s", b)
	}
	if home {
		t.Run("H13-cached-real-IP", func(t *testing.T) {
			roots := x509.NewCertPool()
			cert, err := x509.ParseCertificate(der)
			if err != nil {
				t.Fatal(err)
			}
			roots.AddCert(cert)
			// A single real address serves different names. No DNS is done
			// by the client. Only the exception may reach the TLS origin.
			for _, name := range []string{"bank.example.test", "other.example.test", "blocked.example.test"} {
				c, err := net.DialTimeout("tcp", "127.0.0.1:18080", time.Second)
				if err != nil {
					t.Fatal(err)
				}
				_ = c.SetDeadline(time.Now().Add(4 * time.Second))
				const dst = "127.0.0.1:18443"
				if _, err = fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", dst, dst); err != nil {
					t.Fatal(err)
				}
				resp, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: "CONNECT"})
				if err != nil || resp.StatusCode != 200 {
					t.Fatal("CONNECT", err)
				}
				client := tls.Client(c, &tls.Config{ServerName: name, RootCAs: roots})
				err = client.Handshake()
				_ = client.Close()
				if (err == nil) != (name == "bank.example.test") {
					t.Fatalf("real IP %s: %v", name, err)
				}
			}
		})
		testHomePaths(t, socket, priority, &directHits)
		return
	}
	if single {
		t.Run("single-point-two-clients", func(t *testing.T) {
			testSingleGate(t, socket, &directHits)
		})
	}
	if split {
		testSplitPaths(t, general, &directHits)
		return
	}
	for _, tc := range []struct{ name, host, want string }{{"T01-T02-source-AND-priority", "llm.example.test", "priority"}, {"T04-T05-exclusion", "bank.example.test", "direct"}, {"device-source-OR", "other.example.test", "general"}, {"normal", "common.example.test", "general"}} {
		t.Run(tc.name, func(t *testing.T) {
			got, e := labFetch(tc.host)
			if e != nil || got != tc.want {
				t.Fatalf("want %s, got %q, err=%v", tc.want, got, e)
			}
		})
	}
	t.Run("T04-block-before-exclusion", func(t *testing.T) {
		before := directHits.Load()
		if _, e := labFetch("blocked.example.test"); e == nil || directHits.Load() != before {
			t.Fatal("blocked request reached direct origin")
		}
	})
	t.Run("ipv4-provider-nested-source-OR", func(t *testing.T) {
		before := directHits.Load()
		if _, e := labFetch("203.0.113.7"); e == nil || directHits.Load() != before {
			t.Fatal("CIDR provider or nested OR did not block")
		}
	})

	t.Run("T07-real-DNS-exclusion", func(t *testing.T) {
		ip, e := labQueryDNS("bank.example.test")
		if e != nil || ip != "127.0.0.1" {
			t.Fatalf("exclusion received %q: %v", ip, e)
		}
	})
	t.Run("T07-priority-FakeIP", func(t *testing.T) {
		ip, e := labQueryDNS("llm.example.test")
		if e != nil || !strings.HasPrefix(ip, "198.18.") {
			t.Fatalf("priority received %q: %v", ip, e)
		}
	})
	t.Run("T06-no-foreign-selection", func(t *testing.T) {
		code, _, e := labAPI(socket, "PUT", "/proxies/grp-priority-exit", object("name", "ep-exit-main"))
		if e != nil || code != 400 {
			t.Fatalf("foreign endpoint accepted: %d %v", code, e)
		}
	})
	_ = priority.Close()
	t.Run("T06-dead-priority-no-direct", func(t *testing.T) {
		before := directHits.Load()
		if _, e := labFetch("llm.example.test"); e == nil || directHits.Load() != before {
			t.Fatal("failed priority used direct")
		}
	})
	t.Run("T06-general-survives", func(t *testing.T) {
		got, e := labFetch("common.example.test")
		if e != nil || got != "general" {
			t.Fatalf("general group affected: %q %v", got, e)
		}
	})
	t.Run("T10-invalid-compiler-input-keeps-active", func(t *testing.T) {
		before, _ := os.ReadFile(filepath.Join(bundle, "mihomo.yaml"))
		bad := p
		bad.model = clone(p.model)
		rule(&bad.model, "ai").GroupRef = "missing"
		if _, _, e := Compile(bad, creds, nil); e == nil {
			t.Fatal("bad candidate accepted")
		}
		after, _ := os.ReadFile(filepath.Join(bundle, "mihomo.yaml"))
		if string(before) != string(after) {
			t.Fatal("active candidate overwritten")
		}
		got, e := labFetch("common.example.test")
		if e != nil || got != "general" {
			t.Fatal("active path changed")
		}
	})
}
func labStart(t *testing.T, binary string, args []string, logPath string) {
	t.Helper()
	f, e := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY, 0600)
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.Command(binary, args...)
	cmd.Stdout = f
	cmd.Stderr = f
	if e = cmd.Start(); e != nil {
		_ = f.Close()
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait(); _ = f.Close() })
}
func labProxy(t *testing.T, port, label string) net.Listener {
	t.Helper()
	ln, e := net.Listen("tcp", "127.0.0.1:"+port)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, e := ln.Accept()
			if e != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				r := bufio.NewReader(c)
				req, e := http.ReadRequest(r)
				if e != nil {
					return
				}
				if req.Method == "CONNECT" {
					fmt.Fprint(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
					req, e = http.ReadRequest(r)
					if e != nil {
						return
					}
				}
				if req.URL.Path == "/hold" {
					fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(label), label)
					req, e = http.ReadRequest(r)
					if e != nil || req.URL.Path != "/resume" {
						return
					}
				}
				status := 200
				body := label
				if strings.Contains(req.URL.Path, "health") {
					status = 204
					body = ""
				}
				fmt.Fprintf(c, "HTTP/1.1 %d OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", status, len(body), body)
			}()
		}
	}()
	return ln
}
func labFetch(host string) (string, error) {
	return labFetchPort(host, "18080")
}
func labFetchPort(host, port string) (string, error) { return labFetchFrom(host, port, "") }
func labFetchFrom(host, port, src string) (string, error) {
	p, _ := url.Parse("http://127.0.0.1:" + port)
	tr := &http.Transport{Proxy: http.ProxyURL(p), DisableKeepAlives: true}
	if src != "" {
		tr.DialContext = (&net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(src)}}).DialContext
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 4 * time.Second}
	r, e := client.Get("http://" + host + ":18083/probe")
	if e != nil {
		return "", e
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return "", fmt.Errorf("HTTP %d", r.StatusCode)
	}
	b, e := io.ReadAll(r.Body)
	return string(b), e
}
func labAPI(socket, method, path string, v any) (int, []byte, error) {
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	defer tr.CloseIdleConnections()
	var body io.Reader
	if v != nil {
		body = strings.NewReader(string(jsonBytes(v)))
	}
	req, e := http.NewRequest(method, "http://localhost"+path, body)
	if e != nil {
		return 0, nil, e
	}
	req.Header.Set("Content-Type", "application/json")
	r, e := (&http.Client{Transport: tr, Timeout: time.Second}).Do(req)
	if e != nil {
		return 0, nil, e
	}
	defer r.Body.Close()
	b, e := io.ReadAll(r.Body)
	return r.StatusCode, b, e
}
func labDNS(t *testing.T) {
	t.Helper()
	c, e := net.ListenPacket("udp", "127.0.0.1:53")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = c.Close() })
	go func() {
		buf := make([]byte, 4096)
		for {
			n, a, e := c.ReadFrom(buf)
			if e != nil {
				return
			}
			q := append([]byte{}, buf[:n]...)
			if n < 17 {
				continue
			}
			end := 12
			for end < len(q) && q[end] != 0 {
				end += int(q[end]) + 1
			}
			if end+5 > len(q) {
				continue
			}
			end += 5
			kind := binary.BigEndian.Uint16(q[end-4 : end-2])
			q = q[:end]
			q[2] = 0x81
			q[3] = 0x80
			binary.BigEndian.PutUint16(q[6:8], 0)
			binary.BigEndian.PutUint16(q[8:10], 0)
			binary.BigEndian.PutUint16(q[10:12], 0)
			if kind == 1 {
				binary.BigEndian.PutUint16(q[6:8], 1)
				q = append(q, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 127, 0, 0, 1)
			}
			_, _ = c.WriteTo(q, a)
		}
	}()
}
func labQueryDNS(name string) (string, error) {
	q := []byte{0x45, 0x67, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	for _, s := range strings.Split(name, ".") {
		q = append(q, byte(len(s)))
		q = append(q, s...)
	}
	q = append(q, 0, 0, 1, 0, 1)
	c, e := net.DialTimeout("udp", "127.0.0.1:1053", time.Second)
	if e != nil {
		return "", e
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, e = c.Write(q); e != nil {
		return "", e
	}
	b := make([]byte, 4096)
	n, e := c.Read(b)
	if e != nil {
		return "", e
	}
	if n < 12 || binary.BigEndian.Uint16(b[6:8]) != 1 {
		return "", fmt.Errorf("no single A answer")
	}
	return net.IP(b[n-4 : n]).String(), nil
}

// The first round uses the engine's initial selection. Simulate a verified
// exit, loss and recovery, then leave it open for the actual dead-exit test.
func testSingleGate(t *testing.T, socket string, hits *atomic.Int64) {
	for _, choice := range []string{"", "grp-general", "REJECT", "grp-general"} {
		if choice != "" {
			code, _, e := labAPI(socket, "PUT", "/proxies/"+GateName("general", ""), object("name", choice))
			if e != nil || code != 204 {
				t.Fatal("gate", code, e)
			}
		}
		for _, src := range []string{"127.0.0.2", "127.0.0.254"} {
			for _, host := range []string{"www.common.example.test", "198.51.100.42", "other.example.test", "bank.example.test", "blocked.example.test"} {
				before := hits.Load()
				got, err := labFetchFrom(host, "18080", src)
				direct := host == "other.example.test" || host == "bank.example.test"
				denied := host == "blocked.example.test" || !direct && choice != "grp-general"
				if denied {
					if err == nil || hits.Load() != before {
						t.Fatalf("leak for %s via %s", host, choice)
					}
					continue
				}
				want := "general"
				if direct {
					want = "direct"
				}
				if err != nil || got != want {
					t.Fatalf("single %s via %s got %q want %q: %v", host, choice, got, want, err)
				}
			}
		}
	}
}

func testSplitPaths(t *testing.T, general net.Listener, directHits *atomic.Int64) {
	for _, tc := range []struct{ name, host, want string }{
		{"proxy-domain", "www.common.example.test", "general"},
		{"proxy-cidr", "198.51.100.42", "general"},
		{"direct-exception", "bank.example.test", "direct"},
		{"default-direct", "other.example.test", "direct"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := labFetch(tc.host)
			if err != nil || got != tc.want {
				t.Fatalf("want %q got %q, err=%v", tc.want, got, err)
			}
		})
	}
	t.Run("block-over-exception", func(t *testing.T) {
		before := directHits.Load()
		if _, err := labFetch("blocked.example.test"); err == nil || directHits.Load() != before {
			t.Fatal("unexpected path for blocked domain")
		}
	})
	t.Run("dns", func(t *testing.T) {
		excluded, err := labQueryDNS("bank.example.test")
		if err != nil || excluded != "127.0.0.1" {
			t.Fatal("direct DNS exception failed")
		}
		fake, err := labQueryDNS("common.example.test")
		if err != nil || !strings.HasPrefix(fake, "198.18.") {
			t.Fatal("FakeIP missing")
		}
	})
	t.Run("dead-exit-no-direct", func(t *testing.T) {
		if err := general.Close(); err != nil {
			t.Fatal(err)
		}
		before := directHits.Load()
		if _, err := labFetch("common.example.test"); err == nil || directHits.Load() != before {
			t.Fatal("failed exit opened direct path")
		}
		if got, err := labFetch("other.example.test"); err != nil || got != "direct" {
			t.Fatal("direct control failed")
		}
	})
}

func testHomePaths(t *testing.T, socket string, priority net.Listener, direct *atomic.Int64) {
	check := func(host, want string) {
		t.Helper()
		before := direct.Load()
		got, err := labFetch(host)
		if (want == "" && err == nil) || (want != "" && (err != nil || got != want)) || (want != "direct" && direct.Load() != before) {
			t.Fatalf("%s: got %q, err=%v, want %q", host, got, err, want)
		}
	}
	selectGroup := func(name string) {
		t.Helper()
		code, _, err := labAPI(socket, "PUT", "/proxies/"+PriorityGate, object("name", name))
		if err != nil || code != 204 {
			t.Fatal("gate", code, err)
		}
	}
	t.Run("closed-at-start", func(t *testing.T) { check("llm.example.test", ""); check("common.example.test", "general") })
	t.Run("independent-probes-while-closed", func(t *testing.T) {
		for port, want := range map[string]string{"1537": "general", "1538": "priority"} {
			got, e := labFetchPort("llm.example.test", port)
			if e != nil || got != want {
				t.Fatalf("listener %s got %q want %q: %v", port, got, want, e)
			}
		}
		check("llm.example.test", "")
	})
	selectGroup("grp-aitools")
	t.Run("device-permissions", func(t *testing.T) {
		checkFrom := func(ip, host, want string) {
			t.Helper()
			before := direct.Load()
			got, e := labFetchFrom(host, "18080", "127.0.0."+ip)
			if want == "" && e == nil || want != "" && (e != nil || got != want) || want != "direct" && before != direct.Load() {
				t.Fatalf("client %s to %s: got %q %v want %q", ip, host, got, e, want)
			}
		}
		checkFrom("2", "work.example.test", "")
		checkFrom("2", "llm.example.test", "general")
		checkFrom("2", "bank.example.test", "general")
		checkFrom("2", "blocked.example.test", "")
		checkFrom("3", "bank.example.test", "direct")
		checkFrom("3", "llm.example.test", "priority")
		checkFrom("3", "common.example.test", "")
		checkFrom("4", "llm.example.test", "priority")
		selectGroup("REJECT")
		defer selectGroup("grp-aitools")
		checkFrom("4", "llm.example.test", "")
		checkFrom("4", "common.example.test", "general")
		checkFrom("2", "llm.example.test", "general")
	})
	t.Run("T67-personal-selections", func(t *testing.T) {
		check("www.youtube.com", "priority")
		check("youtu.be", "general")
		check("googlevideo.com", "general")
		check("bank.example.test", "direct")
		check("blocked.example.test", "")
	})
	t.Run("exact-and-pattern", func(t *testing.T) {
		check("only.example.test", "priority")
		check("other.only.example.test", "general")
		check("task-asset-a23-12.media.example.test", "priority")
		check("task-asset-a23-xx.media.example.test", "general")
	})
	t.Run("block-direct-priority-device", func(t *testing.T) {
		check("blocked.example.test", "")
		check("bank.example.test", "direct")
		check("llm.example.test", "priority")
		check("api.openai.com", "priority")
		check("other.example.test", "general")
	})
	t.Run("H12-established-priority", func(t *testing.T) {
		// Use one explicit tunnel. No automatic reconnect or HTTP client retry.
		c, err := net.DialTimeout("tcp", "127.0.0.1:18080", time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		r := bufio.NewReader(c)
		const host = "llm.example.test:18083"
		before := direct.Load()
		if _, err = fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", host, host); err != nil {
			t.Fatal(err)
		}
		if response, err := http.ReadResponse(r, &http.Request{Method: "CONNECT"}); err != nil || response.StatusCode != 200 {
			t.Fatal("CONNECT", err)
		}
		probe := func(path string) {
			t.Helper()
			if _, err := fmt.Fprintf(c, "GET /%s HTTP/1.1\r\nHost: %s\r\n\r\n", path, host); err != nil {
				t.Fatal(path, err)
			}
			resp, err := http.ReadResponse(r, nil)
			if err != nil {
				t.Fatal(path, err)
			}
			defer resp.Body.Close()
			data, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != 200 || string(data) != "priority" || direct.Load() != before {
				t.Fatalf("%s: unexpected path %q, err=%v", path, data, err)
			}
		}
		probe("hold")
		selectGroup("REJECT")
		probe("resume")
		check("llm.example.test", "")
		check("common.example.test", "general")
	})
	selectGroup("REJECT")
	t.Run("revoked", func(t *testing.T) { check("llm.example.test", "") })
	selectGroup("grp-aitools")
	_ = priority.Close()
	t.Run("dead-AItools", func(t *testing.T) { check("llm.example.test", ""); check("common.example.test", "general") })
}
