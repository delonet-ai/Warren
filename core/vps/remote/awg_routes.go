package remote

import (
	"fmt"
	"net/netip"
	"strings"
	"warren/core/lab"
	"warren/core/routing"
)

// A peer's address is cryptographically bound by server-side AllowedIPs.
// Prefix overrides are for literal public IPv4 destinations, never FakeIP.
type AWGRule struct {
	Network string `json:"network"`
	Mode    string `json:"mode"`
}

func awgPortFor(mode string) int {
	switch mode {
	case "split":
		return routing.AWGSplitPort
	case "general":
		return routing.AWGGeneralPort
	case "listed":
		return routing.AWGListedPort
	}
	return 0
}
func validAWGRoutes(mode string, rules []AWGRule) bool {
	if mode == "" || mode == "local" {
		return len(rules) == 0
	}
	if awgPortFor(mode) == 0 || len(rules) > 8 {
		return false
	}
	var seen []netip.Prefix
	for _, r := range rules {
		p, e := netip.ParsePrefix(r.Network)
		if e != nil || !p.Addr().Is4() || p.Masked().String() != r.Network || r.Mode == mode || r.Mode != "block" && awgPortFor(r.Mode) == 0 {
			return false
		}
		for _, reserved := range strings.Split(routing.AWGPrivate+",198.18.0.0/15", ",") {
			if p.Overlaps(netip.MustParsePrefix(reserved)) {
				return false
			}
		}
		for _, prev := range seen {
			if p.Overlaps(prev) {
				return false
			}
		}
		seen = append(seen, p)
	}
	return true
}
func (c awgClient) mode() string {
	if c.Route == "" {
		return "local"
	}
	return c.Route
}
func (s awgServer) routes() map[string]any {
	out := map[string]any{}
	for _, c := range s.Clients {
		out[c.Name] = map[string]any{"peer": digest([]byte(c.Public)), "route": c.mode(), "rules": append([]AWGRule{}, c.Rules...)}
	}
	return out
}

// These chains live and die with the managed AWG QoS table. The terminal
// drop is essential: a failed TPROXY lookup must never become WAN forwarding.
func (s awgServer) capture(lan string) string {
	var b strings.Builder
	const table = "inet warren_qos "
	const add = "add rule " + table
	b.WriteString("add chain " + table + "awg_in { type filter hook prerouting priority -149; policy accept; }\n")
	b.WriteString("add chain " + table + "awg_dns { type nat hook prerouting priority -101; policy accept; }\n")
	b.WriteString(add + "awg_in iifname != \"awg0\" return\n")
	b.WriteString(add + "awg_in meta nfproto ipv6 counter drop\n")
	b.WriteString(add + "awg_in fib daddr type local return\n")
	b.WriteString(add + "awg_in ip daddr { " + routing.AWGPrivate + " } return\n")
	b.WriteString(add + "awg_in meta l4proto { tcp, udp } th dport 53 return\n")
	for _, c := range s.Clients {
		if c.mode() == "local" {
			continue
		}
		fmt.Fprintf(&b, add+"awg_dns iifname \"awg0\" ip saddr %s meta l4proto { tcp, udp } th dport 53 counter dnat ip to %s:1053\n", c.Address, lan)
		emit := func(dst, mode string) {
			fmt.Fprintf(&b, add+"awg_in ip saddr %s %s", c.Address, dst)
			if mode == "block" {
				b.WriteString("counter drop\n")
				return
			}
			fmt.Fprintf(&b, "meta l4proto { tcp, udp } counter tproxy ip to 127.0.0.1:%d meta mark set meta mark | %s accept\n", awgPortFor(mode), lab.Mark)
			// Do not fall through to the peer default when an override has no listener.
			fmt.Fprintf(&b, add+"awg_in ip saddr %s %scounter drop\n", c.Address, dst)
		}
		for _, r := range c.Rules {
			emit("ip daddr "+r.Network+" ", r.Mode)
		}
		emit("", c.mode())
	}
	b.WriteString(add + "awg_in counter drop\n")
	return b.String()
}
