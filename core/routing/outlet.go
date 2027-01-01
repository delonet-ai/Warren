package routing

import (
	"net/netip"
	"slices"
)

// Follow consumes the parent's guarded selector, never a copy of its endpoints.
// ViVPN has a distinct gate. Credentials never enter this model.
type ViVPNPolicy struct {
	OverrideDirect bool     `json:"override_direct,omitempty"`
	Clients        []string `json:"clients"`
	DNS            string   `json:"dns"`
}

func (g Group) Special() bool { return g.Mode == "follow" || g.Mode == "vivpn" }

func sameVPN(a, b *ViVPNPolicy) bool {
	return a == b || a != nil && b != nil && a.DNS == b.DNS && a.OverrideDirect == b.OverrideDirect && slices.Equal(a.Clients, b.Clients)
}
func validateOutlet(g Group, m Model) error {
	bad := invalid("groups", "проверьте режим, адреса клиентов и внутренний DNS ViVPN")
	if (g.Mode == "vivpn") != (g.ViVPN != nil) {
		return bad
	}
	if !g.Special() {
		return nil
	}
	if g.ID == "general" || g.Owner != "user" || g.Members == nil || len(g.Members) > 0 {
		return bad
	}
	if g.Mode == "follow" {
		if !slices.ContainsFunc(m.Groups, func(v Group) bool { return v.ID == "general" && !v.Special() }) {
			return bad
		}
		return nil
	}
	v := g.ViVPN
	if len(v.Clients) == 0 || len(v.Clients) > 16 || !privateDNS(v.DNS) {
		return bad
	}
	seen := map[string]bool{}
	for _, c := range v.Clients {
		ip, err := netip.ParseAddr(c)
		if err != nil || !ip.Is4() || !ip.IsPrivate() || seen[c] || !slices.ContainsFunc(m.Settings.ManagedSources, func(src string) bool { p, _ := netip.ParsePrefix(src); return p.Contains(ip) }) {
			return bad
		}
		seen[c] = true
	}
	for _, other := range m.Groups {
		if other.ID != g.ID && other.ViVPN != nil {
			return invalid("vivpn", "плагин обслуживает одну группу с несколькими списками")
		}
	}
	return nil
}
func privateDNS(s string) bool {
	ip, err := netip.ParseAddr(s)
	return err == nil && ip.Is4() && ip.As4()[0] == 10
}

const vpnProxy = "warren-vivpn-device"
