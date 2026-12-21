// Локальная лаборатория W0. Только loopback внутри контейнера --network=none.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type result struct {
	ID     string `json:"id"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

var results []result
var originHits atomic.Int64
var realityPublic string

const canary = "WARREN_PUBLIC_LAB_CANARY_NOT_A_SECRET"
const root = "/lab"

func check(id string, ok bool, detail string) { results = append(results, result{id, ok, detail}) }
func must(err error) {
	if err != nil {
		panic(err)
	}
}
func save(path string, v any) {
	b, e := json.MarshalIndent(v, "", "  ")
	must(e)
	must(os.WriteFile(path, b, 0600))
}
func textFile(path, s string) { must(os.WriteFile(path, []byte(s), 0600)) }
func obj(v ...any) map[string]any {
	m := map[string]any{}
	for i := 0; i < len(v); i += 2 {
		m[v[i].(string)] = v[i+1]
	}
	return m
}
func digest(path string) string {
	b, e := os.ReadFile(path)
	must(e)
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// Независимые локальные HTTP-выходы возвращают имя выхода. Никакого внешнего dial.
func proxyServer(port, label string) net.Listener {
	l, e := net.Listen("tcp", "127.0.0.1:"+port)
	must(e)
	go func() {
		for {
			c, e := l.Accept()
			if e != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(4 * time.Second))
				br := bufio.NewReader(c)
				r, e := http.ReadRequest(br)
				if e != nil {
					return
				}
				if r.Method == "CONNECT" {
					fmt.Fprint(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
					r, e = http.ReadRequest(br)
					if e != nil {
						return
					}
				}
				status := 200
				if label == "slow" {
					time.Sleep(150 * time.Millisecond)
				}
				body := label
				if strings.Contains(r.URL.Path, "health") {
					status = 204
					body = ""
				}
				fmt.Fprintf(c, "HTTP/1.1 %d OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", status, len(body), body)
			}()
		}
	}()
	return l
}

// Настоящий VLESS Reality handshake с закреплённым Xray. Все ключи одноразовые,
// target TLS и следующий HTTP-выход находятся в том же network=none контейнере.
func startReality() func() {
	key, e := ecdh.X25519().GenerateKey(rand.Reader)
	must(e)
	realityPublic = base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())
	priv, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(e)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"origin.example.test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, e := x509.CreateCertificate(rand.Reader, template, template, &priv.PublicKey, priv)
	must(e)
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}
	target := &http.Server{Addr: "127.0.0.1:18443", TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13, CurvePreferences: []tls.CurveID{tls.X25519}}, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })}
	ln, e := net.Listen("tcp", target.Addr)
	must(e)
	go target.ServeTLS(ln, "", "")
	output := proxyServer("18085", "reality")
	save(root+"/xray.json", obj("log", obj("loglevel", "warning"), "inbounds", []any{obj("tag", "reality-in", "listen", "127.0.0.1", "port", 18444, "protocol", "vless", "settings", obj("decryption", "none", "clients", []any{obj("id", "00000000-0000-4000-8000-000000000001", "flow", "xtls-rprx-vision")}), "streamSettings", obj("network", "tcp", "security", "reality", "realitySettings", obj("target", "127.0.0.1:18443", "serverNames", []string{"origin.example.test"}, "privateKey", base64.RawURLEncoding.EncodeToString(key.Bytes()), "shortIds", []string{"0123456789abcdef"})))}, "outbounds", []any{obj("tag", "lab-output", "protocol", "http", "settings", obj("servers", []any{obj("address", "127.0.0.1", "port", 18085)}))}))
	logFile, e := os.OpenFile(root+"/xray.log", os.O_CREATE|os.O_WRONLY, 0600)
	must(e)
	cmd := exec.Command("/inputs/xray", "run", "-config", root+"/xray.json")
	cmd.Stdout, cmd.Stderr = logFile, logFile
	must(cmd.Start())
	var once sync.Once
	stop := func() {
		once.Do(func() {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			_ = target.Close()
			_ = output.Close()
			_ = logFile.Close()
		})
	}
	for i := 0; i < 50; i++ {
		c, e := net.DialTimeout("tcp", "127.0.0.1:18444", 50*time.Millisecond)
		if e == nil {
			_ = c.Close()
			return stop
		}
		time.Sleep(100 * time.Millisecond)
	}
	stop()
	b, _ := os.ReadFile(root + "/xray.log")
	panic("Xray не запустился: " + string(b))
}

func dnsServer() net.PacketConn {
	c, e := net.ListenPacket("udp", "127.0.0.1:18054")
	must(e)
	go func() {
		b := make([]byte, 4096)
		for {
			n, a, e := c.ReadFrom(b)
			if e != nil {
				return
			}
			q := append([]byte(nil), b[:n]...)
			if len(q) < 17 {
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
			typ := binary.BigEndian.Uint16(q[end-4 : end-2])
			out := append([]byte(nil), q[:end]...)
			out[2] = 0x81
			out[3] = 0x80
			binary.BigEndian.PutUint16(out[6:8], 0)
			binary.BigEndian.PutUint16(out[8:10], 0)
			binary.BigEndian.PutUint16(out[10:12], 0)
			if typ == 1 {
				binary.BigEndian.PutUint16(out[6:8], 1)
				out = append(out, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 127, 0, 0, 1)
			}
			_, _ = c.WriteTo(out, a)
		}
	}()
	return c
}
func queryDNS(host string) (string, error) {
	b := []byte{0x12, 0x34, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	for _, s := range strings.Split(host, ".") {
		b = append(b, byte(len(s)))
		b = append(b, s...)
	}
	b = append(b, 0, 0, 1, 0, 1)
	c, e := net.DialTimeout("udp", "127.0.0.1:18053", time.Second)
	if e != nil {
		return "", e
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	_, e = c.Write(b)
	if e != nil {
		return "", e
	}
	out := make([]byte, 4096)
	n, e := c.Read(out)
	if e != nil {
		return "", e
	}
	out = out[:n]
	if n < 12 || binary.BigEndian.Uint16(out[6:8]) == 0 {
		return "", fmt.Errorf("DNS без ответа A")
	}
	// В фикстуре один A-ответ; RR всегда заканчивается четырьмя байтами IPv4.
	return net.IP(out[n-4:]).String(), nil
}
func config(home string) map[string]any {
	rules := []string{"RULE-SET,blocked,REJECT", "RULE-SET,direct,DIRECT", "RULE-SET,ai,Priority", "DOMAIN,reality.example.test,Reality", "DOMAIN,empty.example.test,Empty", "DOMAIN,dead.example.test,AllDead", "DOMAIN,dead-fallback.example.test,DeadFallback", "DOMAIN,speed.example.test,Speed", "DOMAIN,fallback.example.test,Fallback", "RULE-SET,general,General", "MATCH,DIRECT"}
	providers := map[string]any{}
	for _, n := range []string{"blocked", "direct", "ai", "general"} {
		providers[n] = obj("type", "file", "behavior", "domain", "format", "text", "path", home+"/"+n+".txt")
	}
	health := "http://127.0.0.1:18083/health"
	group := func(name, typ string, members []string) map[string]any {
		return obj("name", name, "type", typ, "proxies", members, "url", health, "interval", 3600, "lazy", false, "empty-fallback", "REJECT")
	}
	return obj("mixed-port", 18080, "allow-lan", false, "bind-address", "127.0.0.1", "mode", "rule", "log-level", "info", "ipv6", false, "find-process-mode", "off", "external-controller-unix", home+"/run/controller.sock", "secret", canary, "profile", obj("store-selected", false, "store-fake-ip", false),
		"dns", obj("enable", true, "listen", "127.0.0.1:18053", "ipv6", false, "enhanced-mode", "fake-ip", "fake-ip-range", "198.18.0.1/16", "fake-ip-filter", []string{"+.direct.example.test", "+.except-ai.example.test", "+.overlap.example.test"}, "nameserver", []string{"udp://127.0.0.1:18054"}, "default-nameserver", []string{"127.0.0.1:18054"}),
		"proxies", []any{obj("name", "main", "type", "http", "server", "127.0.0.1", "port", 18081), obj("name", "ai-node", "type", "http", "server", "127.0.0.1", "port", 18082, "username", "lab", "password", canary), obj("name", "dead-one", "type", "http", "server", "127.0.0.1", "port", 18089), obj("name", "dead-two", "type", "http", "server", "127.0.0.1", "port", 18090), obj("name", "slow-node", "type", "http", "server", "127.0.0.1", "port", 18084), obj("name", "Reality", "type", "vless", "server", "127.0.0.1", "port", 18444, "uuid", "00000000-0000-4000-8000-000000000001", "tls", true, "flow", "xtls-rprx-vision", "servername", "origin.example.test", "client-fingerprint", "chrome", "reality-opts", obj("public-key", realityPublic, "short-id", "0123456789abcdef"))},
		"proxy-providers", obj("empty", obj("type", "file", "path", home+"/empty.json", "health-check", obj("enable", false))),
		"proxy-groups", []any{group("General", "select", []string{"main"}), group("Priority", "select", []string{"ai-node", "dead-one"}), group("Speed", "url-test", []string{"slow-node", "main"}), group("Fallback", "fallback", []string{"dead-one", "main"}), group("AllDead", "url-test", []string{"dead-one", "dead-two"}), group("DeadFallback", "fallback", []string{"dead-one", "dead-two"}), obj("name", "Empty", "type", "select", "use", []string{"empty"}, "empty-fallback", "REJECT")}, "rule-providers", providers, "rules", rules)
}
func fixture(home string) map[string]any {
	must(os.MkdirAll(home+"/run", 0700))
	must(os.Chmod(home+"/run", 0700))
	save(home+"/empty.json", obj("proxies", []any{}))
	for n, v := range map[string]string{"blocked": "+.blocked.example.test\n+.overlap.example.test\n", "direct": "+.direct.example.test\n+.except-ai.example.test\n+.overlap.example.test\n", "ai": "+.ai.example.test\n+.except-ai.example.test\n+.overlap.example.test\n", "general": "+.general.example.test\n+.ai.example.test\n+.except-ai.example.test\n+.overlap.example.test\n"} {
		textFile(home+"/"+n+".txt", v)
	}
	c := config(home)
	save(home+"/config.json", c)
	return c
}
func syntax(home string) (bool, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	b, e := exec.CommandContext(ctx, "/inputs/mihomo", "-t", "-d", home, "-f", home+"/config.json").CombinedOutput()
	return e == nil, string(b)
}
func api(method, path string, v any) (int, []byte, error) {
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", root+"/active/run/controller.sock")
	}}
	defer tr.CloseIdleConnections()
	cl := &http.Client{Transport: tr, Timeout: 3 * time.Second}
	var rd io.Reader
	if v != nil {
		b, _ := json.Marshal(v)
		rd = bytes.NewReader(b)
	}
	r, e := http.NewRequest(method, "http://localhost"+path, rd)
	if e != nil {
		return 0, nil, e
	}
	r.Header.Set("Content-Type", "application/json")
	resp, e := cl.Do(r)
	if e != nil {
		return 0, nil, e
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(resp.Body)
	return resp.StatusCode, b, e
}
func fetch(host string) (string, error) {
	p, _ := url.Parse("http://127.0.0.1:18080")
	tr := &http.Transport{Proxy: http.ProxyURL(p), DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	cl := &http.Client{Transport: tr, Timeout: 3 * time.Second}
	r, e := cl.Get("http://" + host + ":18083/probe")
	if e != nil {
		return "", e
	}
	defer r.Body.Close()
	b, e := io.ReadAll(r.Body)
	if r.StatusCode != 200 {
		return "", fmt.Errorf("HTTP %d", r.StatusCode)
	}
	return string(b), e
}
func expectPath(id, host, want string) {
	s, e := fetch(host)
	check(id, e == nil && s == want, fmt.Sprintf("%s: выход=%q, ожидался=%q, ошибка=%v", host, s, want, e))
}
func rejectPath(id, host string) {
	before := originHits.Load()
	s, e := fetch(host)
	check(id, e != nil && originHits.Load() == before, fmt.Sprintf("запрос отклонён=%t; direct-origin delta=%d; ответ=%q", e != nil, originHits.Load()-before, s))
}
func run() {
	must(os.MkdirAll(root, 0700))
	stopReality := startReality()
	defer stopReality()
	v, e := exec.Command("/inputs/mihomo", "-v").CombinedOutput()
	check("L01-version", e == nil && strings.Contains(string(v), "v1.19.34"), strings.TrimSpace(string(v)))
	proxy1 := proxyServer("18081", "general")
	defer proxy1.Close()
	proxy2 := proxyServer("18082", "priority")
	defer proxy2.Close()
	slow := proxyServer("18084", "slow")
	defer slow.Close()
	dns := dnsServer()
	defer dns.Close()
	origin := &http.Server{Addr: "127.0.0.1:18083", Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(204)
			return
		}
		originHits.Add(1)
		fmt.Fprint(w, "direct")
	})}
	ln, e := net.Listen("tcp", origin.Addr)
	must(e)
	go origin.Serve(ln)
	defer origin.Close()
	fixture(root + "/active")
	before := digest(root + "/active/config.json")
	ok, out := syntax(root + "/active")
	check("L02-local-syntax", ok && !strings.Contains(out, canary), fmt.Sprintf("syntax=%t; canary в логе=%t", ok, strings.Contains(out, canary)))
	bad := fixture(root + "/bad")
	bad["rules"] = []string{"MATCH,missing-group"}
	save(root+"/bad/config.json", bad)
	ok, out = syntax(root + "/bad")
	check("L03-invalid-candidate", !ok && digest(root+"/active/config.json") == before, fmt.Sprintf("невалидный кандидат отклонён=%t; active не изменён; canary в ошибке=%t", !ok, strings.Contains(out, canary)))
	reality := fixture(root + "/reality")
	reality["proxies"] = []any{obj("name", "reality", "type", "vless", "server", "192.0.2.1", "port", 443, "uuid", "00000000-0000-4000-8000-000000000001", "tls", true, "udp", true, "flow", "xtls-rprx-vision", "servername", "example.test", "client-fingerprint", "chrome", "reality-opts", obj("public-key", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "short-id", "0123456789abcdef"))}
	reality["proxy-groups"] = []any{}
	reality["proxy-providers"] = obj()
	reality["rules"] = []string{"MATCH,reality"}
	save(root+"/reality/config.json", reality)
	ok, out = syntax(root + "/reality")
	check("L04-reality-syntax", ok, fmt.Sprintf("VLESS Reality парсится=%t; handshake не испытывался", ok))
	// -t разрешено изменять staging: измеряем содержимое нового home, не объявляем его чистой функцией.
	entries, e := os.ReadDir(root + "/reality")
	must(e)
	names := []string{}
	for _, f := range entries {
		names = append(names, f.Name())
	}
	check("L05-staging-isolation", digest(root+"/active/config.json") == before, "staging после -t: "+strings.Join(names, ", ")+"; сеть контейнера только loopback")
	logFile, e := os.OpenFile(root+"/engine.log", os.O_CREATE|os.O_WRONLY, 0600)
	must(e)
	defer logFile.Close()
	cmd := exec.Command("/inputs/mihomo", "-d", root+"/active", "-f", root+"/active/config.json")
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	must(cmd.Start())
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	ready := false
	for i := 0; i < 60; i++ {
		s, _, e := api("GET", "/version", nil)
		if e == nil && s == 200 {
			ready = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	check("L06-controller-ready", ready, "локальный Unix controller отвечает /version без Authorization; каталог 0700")
	if !ready {
		b, _ := os.ReadFile(root + "/engine.log")
		panic(string(b))
	}
	fi, e := os.Stat(root + "/active/run/controller.sock")
	must(e)
	check("L07-socket-permissions", fi.Mode().Perm() == 0666, fmt.Sprintf("socket=%04o; доступ ограничивается каталогом 0700, не secret", fi.Mode().Perm()))
	expectPath("L08-general", "general.example.test", "general")
	expectPath("L09-priority", "ai.example.test", "priority")
	expectPath("L10-exclusion", "except-ai.example.test", "direct")
	rejectPath("L11-block-over-exclusion", "overlap.example.test")
	s, _, e := api("PUT", "/proxies/Priority", obj("name", "main"))
	check("L12-nonmember-choice", e == nil && s == 400, fmt.Sprintf("выбор узла другой группы: HTTP %d", s))
	expectPath("L13-priority-unchanged", "ai.example.test", "priority")
	ip, e := queryDNS("direct.example.test")
	check("L14-dns-exclusion", e == nil && ip == "127.0.0.1", fmt.Sprintf("real IP=%s; ошибка=%v", ip, e))
	ip, e = queryDNS("ai.example.test")
	check("L15-dns-fakeip", e == nil && strings.HasPrefix(ip, "198.18."), fmt.Sprintf("FakeIP=%s; ошибка=%v", ip, e))
	// Дождаться начальных health checks; не считать неизвестный первый узел живым.
	for i := 0; i < 80; i++ {
		_, data, _ := api("GET", "/proxies/Speed", nil)
		var state map[string]any
		_ = json.Unmarshal(data, &state)
		if state["now"] == "main" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	expectPath("L16-urltest", "speed.example.test", "general")
	expectPath("L17-fallback", "fallback.example.test", "general")
	rejectPath("L18-empty-group", "empty.example.test")
	for _, node := range []string{"dead-one", "dead-two"} {
		_, _, _ = api("GET", "/proxies/"+node+"/delay?timeout=300&url=http%3A%2F%2F127.0.0.1%3A18083%2Fhealth", nil)
	}
	rejectPath("L19-all-dead-urltest", "dead.example.test")
	rejectPath("L20-all-dead-fallback", "dead-fallback.example.test")
	s, b, e := api("GET", "/proxies/DeadFallback", nil)
	var group map[string]any
	_ = json.Unmarshal(b, &group)
	check("L21-dead-is-not-empty", e == nil && s == 200 && group["now"] == "dead-one", fmt.Sprintf("все dead: now=%v; empty-fallback=REJECT не заменяет непустую группу", group["now"]))
	s, _, e = api("PUT", "/proxies/Priority", obj("name", "dead-one"))
	check("L22-select-dead", e == nil && s == 204, fmt.Sprintf("API принял недоступный endpoint: HTTP %d; это не readiness", s))
	rejectPath("L23-priority-failure", "ai.example.test")
	expectPath("L24-general-survives", "general.example.test", "general")
	_, _, _ = api("PUT", "/proxies/Priority", obj("name", "ai-node"))
	expectPath("L33-reality-handshake", "reality.example.test", "reality")
	stopReality()
	rejectPath("L34-reality-refused-no-direct", "reality.example.test")
	expectPath("L35-general-after-reality-failure", "general.example.test", "general")
	outside := fixture(root + "/outside")
	save(root+"/outside/config.json", outside)
	s, b, e = api("PUT", "/configs", obj("path", root+"/outside/config.json"))
	check("L25a-reload-safe-path", e == nil && s == 400 && bytes.Contains(b, []byte("not subpath")), fmt.Sprintf("reload вне home: HTTP %d; %s", s, b))
	device := fixture(root + "/active/device")
	device["external-controller-unix"] = root + "/active/run/controller.sock"
	rs := device["rules"].([]string)
	device["rules"] = append(append([]string{}, rs[:3]...), append([]string{"SRC-IP-CIDR,127.0.0.1/32,General"}, rs[3:]...)...)
	save(root+"/active/device/config.json", device)
	s, b, e = api("PUT", "/configs", obj("path", root+"/active/device/config.json"))
	check("L25b-controller-reload", e == nil && s == 204, fmt.Sprintf("reload HTTP %d; ответ=%s; не является commit Warren", s, b))
	if e != nil || s != 204 {
		panic("не удалось подготовить проверку device rules")
	}
	time.Sleep(150 * time.Millisecond)
	expectPath("L26-priority-over-device", "ai.example.test", "priority")
	expectPath("L27-device-catchall", "unlisted.example.test", "general")
	expectPath("L28-exclusion-over-device", "except-ai.example.test", "direct")
	ok, out = syntax(root + "/bad")
	check("L30-live-invalid-staging", !ok && digest(root+"/active/config.json") == before, "невалидный staging отклонён при работающем движке; active YAML не изменён")
	expectPath("L31-active-after-invalid", "ai.example.test", "priority")
	expectPath("L32-cached-real-ip", "127.0.0.1", "general")
	b, e = os.ReadFile(root + "/engine.log")
	must(e)
	check("L29-log-canary", !bytes.Contains(b, []byte(canary)), fmt.Sprintf("canary в обычном журнале=%t", bytes.Contains(b, []byte(canary))))
}
func main() {
	defer func() {
		if v := recover(); v != nil {
			check("lab-fatal", false, fmt.Sprint(v))
		}
		passed := 0
		for _, r := range results {
			if r.Passed {
				passed++
			}
		}
		report := obj("schema_version", 1, "checked_at", time.Now().UTC().Format(time.RFC3339), "isolation", "Docker network=none; read-only root; cap-drop=ALL; no ports; tmpfs /lab", "passed", passed, "failed", len(results)-passed, "checks", results, "not_tested", []string{"VLESS Reality с реальным VPS и внешней TLS-целью", "TProxy/nftables/fw4/procd и LAN-путь", "SIGKILL/reboot guard", "ресурсы и производительность R5S", "IPv6 и UDP-путь"})
		b, _ := json.MarshalIndent(report, "", "  ")
		fmt.Println(string(b))
		if passed != len(results) {
			os.Exit(1)
		}
	}()
	run()
}
