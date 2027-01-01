package remote

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
	"warren/core/routing"
)

func awgFixture() awgServer {
	key := func(n byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{n}, 32)) }
	return awgServer{Private: key(1), Public: key(2), Params: [9]int{4, 40, 140, 80, 130, 101, 102, 103, 104}, Clients: []awgClient{{Name: "phone", Address: "172.27.86.2/32", Public: key(3), PSK: key(4), Profile: "priority", Resource: "192.168.7.15"}}}
}
func TestAWGProfileAndScope(t *testing.T) {
	lan := netip.MustParsePrefix("192.168.7.1/24")
	s := awgFixture()
	for _, ip := range []string{"192.168.7.0", "192.168.7.1", "192.168.7.255", "192.168.8.4", "::1", "192.168.7.2/24", "127.0.0.1"} {
		if inLAN(lan, ip) {
			t.Fatal("forbidden LAN target", ip)
		}
	}
	a := Action{Op: "awg-create", Sequence: 1, Resource: "192.168.7.57", Client: "laptop"}
	if !a.valid() || !s.allows(a, lan) || s.nextIP() != "172.27.86.3/32" {
		t.Fatal("cannot add")
	}
	for _, change := range []func(*Action){
		func(a *Action) { a.Op = "awg-install" }, func(a *Action) { a.Op = "awg-revoke" }, func(a *Action) { a.Client = "../bad" }, func(a *Action) { a.Profile = "priority" }, func(a *Action) { a.Resource = "0.0.0.0/0" }, func(a *Action) { a.Client = "phone" }, func(a *Action) { a.Resource = "192.168.6.1" },
	} {
		b := a
		change(&b)
		if b.valid() && s.allows(b, lan) {
			t.Fatal("accepted", b)
		}
	}
	if !s.sameConfig(s.config()) || s.sameConfig(strings.Replace(s.config(), "H1 = 101", "H1 = 109", 1)) || s.sameConfig(strings.Replace(s.config(), s.Clients[0].PSK, s.Public, 1)) {
		t.Fatal("config drift")
	}
	config := s.clientConfig(s.Clients[0], "CLIENT_ONLY", lan.Addr().String())
	if strings.Contains(config, s.Private) || strings.Contains(config, "0.0.0.0/0") || !strings.Contains(config, "AllowedIPs = 172.27.86.1/32, 192.168.7.15/32") {
		t.Fatal("route or key leak")
	}
	stamp := s.handshakes(s.Clients[0].Public + " 123\nunknown 125\n")
	if len(stamp) != 1 || stamp["phone"] != 123 {
		t.Fatal("session projection")
	}
	for _, clients := range [][]awgClient{s.Clients, {}} {
		s.Clients = clients
		data, _ := json.Marshal(s)
		var r awgServer
		if routing.DecodeObject(data, &r) != nil || !r.valid(lan) || s.config() != r.config() {
			t.Fatal("persistence", len(clients))
		}
		view, _ := json.Marshal([]any{r.resources(), r.peers(), stamp})
		if bytes.Contains(view, []byte(s.Private)) || bytes.Contains(view, []byte(s.Public)) || bytes.Contains(data, []byte("CLIENT_ONLY")) {
			t.Fatal("secret projection")
		}
	}
}
func TestAWGRules(t *testing.T) {
	s := awgFixture()
	live := "iifname awg0 drop comment \"warren-awg-input\" # handle 28\naccept comment \"other\" # handle 31"
	b, e := awgBatch("forward", live, s.fw("forward"))
	if e != nil || !strings.Contains(b, "handle 28") || strings.Contains(b, "handle 31") || strings.Index(b, "warren-awg-forward") > strings.Index(b, "warren-awg-resource") || !strings.Contains(b, "ip daddr 192.168.7.15 accept") {
		t.Fatal("wrong transaction")
	}
	if _, e = awgBatch("forward", strings.Replace(live, "28", "28;flush", 1), ""); e == nil {
		t.Fatal("invalid handle")
	}
	s.Clients = nil
	if strings.Contains(s.fw("forward"), "warren-awg-resource") {
		t.Fatal("grant remained")
	}
	_, rules, e := buildQoS(nil, Action{}, true)
	if e != nil || bytes.Contains(rules, []byte("ip saddr")) {
		t.Fatal("empty profile")
	}
}

func TestAWGPeerRouting(t *testing.T) {
	s := awgFixture()
	c := s.Clients[0]
	old := s.clientConfig(c, "secret", "192.168.7.1")
	if strings.Contains(old, "DNS =") || strings.Contains(s.capture("192.168.7.1"), "tproxy") {
		t.Fatal("implicit grant")
	}
	rules := []AWGRule{{"8.8.8.8/32", "block"}, {"1.1.1.0/24", "general"}}
	a := Action{Sequence: 1, Op: "awg-route", Client: c.Name, Route: "listed", Rules: rules}
	if !a.valid() || !s.allows(a, netip.Prefix{}) {
		t.Fatal("valid route")
	}
	for _, op := range []string{"qos", "vpn-up", "awg-revoke", "awg-install", "health"} {
		b := a
		b.Op = op
		if b.valid() {
			t.Fatal(op)
		}
	}
	for _, r := range [][]AWGRule{{{"10.0.0.0/8", "block"}}, {{"1.1.1.1/24", "general"}}, {{"1.1.1.1/32", "direct"}}, {{"198.18.0.2/32", "general"}}, {{"::/0", "block"}}, {{"8.8.8.8/32;", "block"}}, {{"1.1.1.1/32", "listed"}}, append(rules, AWGRule{"1.1.1.1/32", "block"})} {
		if validAWGRoutes("listed", r) {
			t.Fatal("accepted unsafe exception", r)
		}
	}
	c.Route = a.Route
	c.Rules = rules
	s.Clients[0] = c
	if s.allows(a, netip.Prefix{}) || validAWGRoutes("local", rules) || validAWGRoutes("other", nil) {
		t.Fatal("invalid or redundant action")
	}
	conf := s.clientConfig(c, "secret", "192.168.7.1")
	if !strings.Contains(conf, "DNS = 172.27.86.1\n") || !strings.Contains(conf, "AllowedIPs = 0.0.0.0/0, ::/0") {
		t.Fatal("incomplete profile")
	}
	s.Clients = append(s.Clients, awgClient{Name: "local", Address: "172.27.86.3/32"})
	nft := s.capture("192.168.7.1")
	if strings.Contains(nft, "172.27.86.3") || strings.Contains(s.fw("input"), "172.27.86.3") || !strings.Contains(nft, "dnat ip to 192.168.7.1:1053") || strings.Contains(s.fw("forward"), "tproxy") {
		t.Fatal("scope")
	}
	for _, pattern := range []string{"iifname != \"awg0\" return", "fib daddr type local return", "192.168.0.0/16", "th dport 53 return", "ip daddr 8.8.8.8/32 counter drop", "tproxy ip to 127.0.0.1:16532", "ip daddr 1.1.1.0/24 counter drop", "tproxy ip to 127.0.0.1:16533", "counter drop"} {
		var ok bool
		_, nft, ok = strings.Cut(nft, pattern)
		if !ok {
			t.Fatal("rule order", pattern)
		}
	}
	for profile, rate := range map[string]string{"limit_1mbit": "125000", "limit_10mbit": "1250000"} {
		for _, restore := range []bool{false, true} {
			_, q, err := qosBatch([]peer{{"phone", c.Address, profile}}, Action{}, true, restore)
			if err != nil || bytes.Count(q, []byte("limit rate over")) != 2 {
				t.Fatalf("%s restore=%t: expected two limits, err=%v", profile, restore, err)
			}
			for _, path := range []string{"prerouting iifname awg0 ip saddr", "postrouting oifname awg0 ip daddr"} {
				if !bytes.Contains(q, []byte(path+" 172.27.86.2 limit rate over "+rate+" bytes/second drop")) {
					t.Fatalf("%s restore=%t: incorrect decimal rate on %s", profile, restore, path)
				}
			}
		}
	}
}

func TestAWGReservedAddress(t *testing.T) {
	s := awgFixture()
	s.Clients = nil
	if s.nextIP(map[string]bool{"172.27.86.2/32": true}) != "172.27.86.3/32" {
		t.Fatal("reused active policy address")
	}
}

func TestAWGFirewallInventoryAndExclusiveRestore(t *testing.T) {
	var rows []any
	for _, key := range []string{"fw4/input", "fw4/forward", "warren_qos/awg_in", "warren_qos/prerouting", "warren_qos/postrouting", "warren_qos/awg_dns"} {
		table, name, _ := strings.Cut(key, "/")
		rows = append(rows, map[string]any{"chain": map[string]string{"family": "inet", "table": table, "name": name}})
	}
	data, _ := json.Marshal(map[string]any{"nftables": rows})
	if !awgChainsReady(data) || awgChainsReady(nil) {
		t.Fatal("invalid AWG readiness")
	}
	for _, bad := range []string{"awg_in", "awg_dns", "input", "forward", "postrouting", "prerouting", "inet", "warren_qos"} {
		if awgChainsReady(bytes.ReplaceAll(data, []byte(`"`+bad+`"`), []byte(`"other"`))) {
			t.Fatal(bad)
		}
	}
	s := awgFixture()
	s.Clients[0].Route = "split"
	_, rules, err := qosBatch(s.peers(), Action{}, true, true)
	if err != nil || !bytes.HasPrefix(rules, []byte("create table inet warren_qos\n")) || bytes.Contains(rules, []byte("delete")) || !bytes.Contains(rules, []byte("set cs5")) {
		t.Fatal("unsafe restore")
	}
}

func TestAWGLimitUpgrade(t *testing.T) {
	p := peer{"phone", "172.27.86.2/32", "limit_10mbit"}
	up := `iifname "awg0" ip saddr 172.27.86.2 limit rate over 1250 kbytes/second drop comment "warren_phone_limit_10mbit_saddr" # handle 7`
	down := `oifname "awg0" ip daddr 172.27.86.2 limit rate over 1250 kbytes/second drop comment "warren_phone_limit_10mbit_daddr" # handle 9`
	build := func(in, out string) string {
		return awgLimitUpgrade([]peer{p}, map[string]string{"prerouting": in, "postrouting": out})
	}
	want := `replace rule inet warren_qos prerouting handle 7 iifname "awg0" ip saddr 172.27.86.2 limit rate over 1250000 bytes/second drop comment "warren_phone_limit_10mbit_saddr"
replace rule inet warren_qos postrouting handle 9 oifname "awg0" ip daddr 172.27.86.2 limit rate over 1250000 bytes/second drop comment "warren_phone_limit_10mbit_daddr"
`
	if got := build("counter # handle 4\n\t"+up, down); got != want {
		t.Fatalf("unexpected upgrade %q", got)
	}
	for _, other := range []string{"", up + "\n" + up, up + "x",
		strings.Replace(up, "phone", "another", 1),
		strings.Replace(up, "awg0", "wan", 1),
		strings.Replace(up, "86.2", "86.3", 1),
		strings.Replace(up, "1250 kbytes", "1250000 bytes", 1)} {
		if build(other, down) != "" {
			t.Fatal("changed a missing, ambiguous, current or foreign rule")
		}
	}
	p.Profile = "limit_1mbit"
	if build(up, down) != "" {
		t.Fatal("applied a stale profile")
	}
	small := func(s string) string {
		return strings.NewReplacer("1250 kbytes", "125 kbytes", "10mbit", "1mbit", "1250000 bytes", "125000 bytes").Replace(s)
	}
	if build(small(up), small(down)) != small(want) {
		t.Fatal("incorrect 1 Mbit/s upgrade")
	}
}
