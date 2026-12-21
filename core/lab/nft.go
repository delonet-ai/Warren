package lab

import (
	"encoding/json"
	"fmt"
	"strings"
)

func nftQuote(s string) string { b, _ := json.Marshal(s); return string(b) }
func nftSet(values []string, quote bool) string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if quote {
			v = nftQuote(v)
		}
		out = append(out, v)
	}
	return "{ " + strings.Join(out, ", ") + " }"
}

// Guard remains independent of the engine and controller. Captured traffic is
// delivered locally, while any attempted direct forwarding from managed sources
// is dropped before fw4 accepts established traffic. Local management is exempt.
func rules(s Spec, active bool, replace bool) string {
	var b strings.Builder
	if replace {
		fmt.Fprintf(&b, "delete table inet %s\n", Table)
	}
	fmt.Fprintf(&b, "table inet %s {\n comment %s\n", Table, nftQuote(tag(s)))
	fmt.Fprintf(&b, "set ingress { type ifname; elements = %s; }\n", nftSet(s.Interfaces, true))
	fmt.Fprintf(&b, "set sources { type ipv4_addr; flags interval; auto-merge; elements = %s; }\n", nftSet(s.Sources, false))
	fmt.Fprintf(&b, "chain guard { type filter hook forward priority -10; policy accept;\n iifname @ingress ip saddr @sources ip daddr %s return\n iifname @ingress ip saddr @sources counter drop comment \"managed-forward-block\"\n iifname @ingress meta nfproto ipv6 counter drop comment \"managed-ipv6-block\"\n }\n", s.LANPrefix)
	if active {
		fmt.Fprintf(&b, "chain capture { type filter hook prerouting priority -150; policy accept;\n iifname @ingress ip saddr @sources fib daddr type local return\n iifname @ingress ip saddr @sources ip daddr %s return\n iifname @ingress ip saddr @sources meta l4proto { tcp, udp } th dport 53 return\n iifname @ingress ip saddr @sources meta l4proto { tcp, udp } counter meta mark set meta mark | %s tproxy ip to 127.0.0.1:1536 accept comment \"managed-tproxy\"\n }\n", s.LANPrefix, Mark)
		// DNS is NATed to a concrete local LAN address; no route_localnet or broad
		// dnsmasq rewrite is required. Router-origin bootstrap DNS is untouched.
		fmt.Fprintf(&b, "chain dns { type nat hook prerouting priority -100; policy accept;\n iifname @ingress ip saddr @sources meta l4proto { tcp, udp } th dport 53 counter dnat ip to %s:1053 comment \"managed-dns\"\n }\n", s.LANIP)
	}
	b.WriteString("}\n")
	return b.String()
}
func faultRules(s Spec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "add chain inet %s endpoint_fault { type filter hook output priority 0; policy accept; }\n", Table)
	for _, t := range s.Targets {
		fmt.Fprintf(&b, "add rule inet %s endpoint_fault ip daddr %s tcp dport %d counter reject comment \"lab-endpoint-fault\"\n", Table, t.IP, t.Port)
	}
	return b.String()
}
