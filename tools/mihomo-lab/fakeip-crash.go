// An isolated process regression for T41. Build only this file; run in Docker
// network=none. All listeners and requests stay on the container loopback.
package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type result struct {
	ID     string `json:"id"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

var checks []result

func check(id string, ok bool, detail string) { checks = append(checks, result{id, ok, detail}) }
func must(e error) {
	if e != nil {
		panic(e)
	}
}
func origin(port, label string) func() {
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
				_ = c.SetDeadline(time.Now().Add(3 * time.Second))
				reader := bufio.NewReader(c)
				req, e := http.ReadRequest(reader)
				if e != nil {
					return
				}
				if req.Method == "CONNECT" {
					fmt.Fprint(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
					if _, e = http.ReadRequest(reader); e != nil {
						return
					}
				}
				fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(label), label)
			}()
		}
	}()
	return func() { _ = l.Close() }
}

func dns(host string) string {
	c, e := net.DialTimeout("udp", "127.0.0.1:18053", time.Second)
	must(e)
	defer c.Close()
	must(c.SetDeadline(time.Now().Add(2 * time.Second)))
	b := make([]byte, 12)
	binary.BigEndian.PutUint16(b, 1234)
	binary.BigEndian.PutUint16(b[2:], 0x100)
	binary.BigEndian.PutUint16(b[4:], 1)
	for _, s := range strings.Split(host, ".") {
		b = append(b, byte(len(s)))
		b = append(b, s...)
	}
	b = append(b, 0, 0, 1, 0, 1)
	_, e = c.Write(b)
	must(e)
	answer := make([]byte, 4096)
	n, e := c.Read(answer)
	must(e)
	if n < 16 || binary.BigEndian.Uint16(answer[6:8]) != 1 {
		panic("bad DNS answer")
	}
	return net.IP(answer[n-4 : n]).String()
}
func fetch(ip string) (string, error) {
	p, _ := url.Parse("http://127.0.0.1:18080")
	tr := &http.Transport{Proxy: http.ProxyURL(p), DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	cl := &http.Client{Transport: tr, Timeout: 2 * time.Second}
	r, e := cl.Get("http://" + ip + ":80/probe")
	if e != nil {
		return "", e
	}
	defer r.Body.Close()
	b, e := io.ReadAll(io.LimitReader(r.Body, 128))
	if e != nil {
		return "", e
	}
	if r.StatusCode != 200 {
		return "", fmt.Errorf("HTTP %d", r.StatusCode)
	}
	return string(b), nil
}
func config(home string) {
	must(os.MkdirAll(home, 0700))
	must(os.MkdirAll(home+"/run", 0700))
	proxies := []any{}
	rules := []string{}
	for i, name := range []string{"a", "b", "c", "d"} {
		proxies = append(proxies, map[string]any{"name": name, "type": "http", "server": "127.0.0.1", "port": 18081 + i})
		rules = append(rules, "DOMAIN,"+name+".example.test,"+name)
	}
	rules = append(rules, "MATCH,REJECT")
	c := map[string]any{"mixed-port": 18080, "allow-lan": false, "bind-address": "127.0.0.1", "mode": "rule", "log-level": "warning", "ipv6": false, "profile": map[string]any{"store-fake-ip": true}, "external-controller-unix": home + "/run/controller.sock", "dns": map[string]any{"enable": true, "listen": "127.0.0.1:18053", "enhanced-mode": "fake-ip", "fake-ip-range": "198.18.0.1/24", "nameserver": []string{"127.0.0.1"}}, "proxies": proxies, "rules": rules}
	b, e := json.Marshal(c)
	must(e)
	must(os.WriteFile(home+"/config.json", b, 0600))
}
func start(home, version string) (*exec.Cmd, *os.File) {
	log, e := os.OpenFile(home+"/engine.log", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	must(e)
	cmd := exec.Command("/inputs/mihomo", "-d", home, "-f", home+"/config.json")
	cmd.Stdout = log
	cmd.Stderr = log
	must(cmd.Start())
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", home+"/run/controller.sock")
	}}
	defer tr.CloseIdleConnections()
	cl := &http.Client{Transport: tr, Timeout: 300 * time.Millisecond}
	for i := 0; i < 100; i++ {
		r, e := cl.Get("http://localhost/version")
		if e == nil {
			var v struct {
				Version string `json:"version"`
			}
			e = json.NewDecoder(r.Body).Decode(&v)
			r.Body.Close()
			if e == nil && v.Version == version {
				return cmd, log
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	_ = log.Close()
	panic("engine not ready: " + home)
}
func stop(cmd *exec.Cmd, log *os.File, crash bool) {
	if crash {
		_ = cmd.Process.Kill()
	} else {
		_ = cmd.Process.Signal(syscall.SIGTERM)
	}
	_ = cmd.Wait()
	_ = log.Close()
}
func expect(id, ip, want string) {
	got, e := fetch(ip)
	check(id, e == nil && got == want, fmt.Sprintf("path=%q expected=%q error=%v", got, want, e))
}
func run(version string) {
	for i, name := range []string{"a", "b", "c", "d"} {
		defer origin(fmt.Sprint(18081+i), name)()
	}
	home := "/lab/fresh"
	config(home)
	cmd, log := start(home, version)
	a, b := dns("a.example.test"), dns("b.example.test")
	expect("fresh-before-crash-a", a, "a")
	expect("fresh-before-crash-b", b, "b")
	stop(cmd, log, true)
	cmd, log = start(home, version)
	expect("fresh-cached-after-SIGKILL-a", a, "a")
	expect("fresh-cached-after-SIGKILL-b", b, "b")
	c := dns("c.example.test")
	expect("fresh-new-domain", c, "c")
	check("fresh-no-address-reuse", c != a && c != b, "old="+a+","+b+" new="+c)
	expect("fresh-cached-after-new-DNS-a", a, "a")
	expect("fresh-cached-after-new-DNS-b", b, "b")
	stop(cmd, log, false)
	home = "/lab/checkpoint"
	config(home)
	cmd, log = start(home, version)
	a = dns("a.example.test")
	stop(cmd, log, false)
	cmd, log = start(home, version)
	b, c = dns("b.example.test"), dns("c.example.test")
	stop(cmd, log, true)
	cmd, log = start(home, version)
	d := dns("d.example.test")
	expect("checkpoint-new-domain", d, "d")
	check("checkpoint-no-address-reuse", d != a && d != b && d != c, "old="+a+","+b+","+c+" new="+d)
	expect("checkpoint-cached-a", a, "a")
	expect("checkpoint-cached-b", b, "b")
	expect("checkpoint-cached-c", c, "c")
	stop(cmd, log, false)
}
func main() {
	failed := 0
	defer func() {
		if e := recover(); e != nil {
			check("harness", false, fmt.Sprint(e))
		}
		for _, c := range checks {
			if !c.Passed {
				failed++
			}
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"checks": checks, "passed": len(checks) - failed, "failed": failed, "scope": "isolated explicit HTTP inbound; no router/TProxy"})
		if failed > 0 {
			os.Exit(1)
		}
	}()
	if len(os.Args) != 2 {
		panic("expected engine build version")
	}
	must(os.MkdirAll(filepath.Clean("/lab"), 0700))
	run(os.Args[1])
}
