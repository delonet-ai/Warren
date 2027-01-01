package routing

import (
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// DeviceAccess is an override for one managed source. Missing overrides
// preserve the old profile. Peer is a binding to the AWG public key, not
// an address or a display name. Reserved grants are inert until supported.
type DeviceAccess struct {
	Source    string   `json:"source"`
	Peer      string   `json:"peer,omitempty"`
	Mode      string   `json:"mode"`
	Groups    []string `json:"groups,omitempty"`
	Exclude   bool     `json:"exclude"`
	ViVPN     string   `json:"vivpn,omitempty"`
	RainyDay  bool     `json:"rainy_day,omitempty"`
	Resources []string `json:"resources,omitempty"`
}

var peerID = regexp.MustCompile("^[a-f0-9]{64}$")

func validateDevices(m Model) error {
	if len(m.Settings.Devices) == 0 {
		return nil
	}
	bad := invalid("devices", "проверьте источник, группы и права устройства")
	if len(m.Settings.Devices) > 129 {
		return bad
	}
	groups := map[string]Group{}
	for _, g := range m.Groups {
		groups[g.ID] = g
	}
	if g, ok := groups["general"]; !ok || g.Special() {
		return bad
	}
	used := map[string]bool{}
	for _, d := range m.Settings.Devices {
		p, err := netip.ParsePrefix(d.Source)
		if err != nil || !p.Addr().Is4() || p.Bits() != 32 || d.Source != p.String() || used[d.Source] || d.Resources != nil || d.RainyDay {
			return bad
		}
		used[d.Source] = true
		if d.Peer != "" {
			addr := p.Addr().As4()
			if !peerID.MatchString(d.Peer) || used[d.Peer] || !netip.MustParsePrefix("172.27.86.0/24").Contains(p.Addr()) || addr[3] < 2 || addr[3] > 254 || containsCIDR(m.Settings.ManagedSources, p.Addr()) {
				return bad
			}
			used[d.Peer] = true
		} else if !slices.Contains(m.Settings.ManagedSources, d.Source) {
			return bad
		}
		if d.Mode != "custom" && (d.Mode != "home" || len(d.Groups) != 0) {
			return bad
		}
		seen := map[string]bool{}
		for _, id := range d.Groups {
			g, ok := groups[id]
			if seen[id] || !ok || g.ViVPN != nil {
				return bad
			}
			seen[id] = true
		}
		if d.ViVPN != "" {
			vpn := groups[d.ViVPN].ViVPN
			if vpn == nil || d.Peer == "" && !slices.Contains(vpn.Clients, p.Addr().String()) {
				return invalid("devices", "устройство не разрешено в группе ViVPN")
			}
		}
	}
	return nil
}

// Build the same ordered decisions for the compiler and the explanation.
// A matched protected route remains terminal even if its group rejects it.
func deviceRules(m Model, d DeviceAccess) []Rule {
	var block, corp, public []Rule
	var vpn string
	for _, g := range m.Groups {
		if g.ViVPN != nil {
			vpn = g.ID
		}
	}
	src := netip.MustParsePrefix(d.Source).Addr()
	for _, r := range m.Rules {
		if len(r.SourceCIDRs) > 0 && !containsCIDR(r.SourceCIDRs, src) {
			continue
		}
		r.SourceCIDRs = []string{d.Source}
		switch {
		case r.Action == "block":
			block = append(block, r)
		case vpn != "" && r.GroupRef == vpn:
			if d.ViVPN != vpn {
				r.Action = "block"
				r.GroupRef = ""
			}
			corp = append(corp, r)
		case r.Phase == "exclusion":
			if d.Exclude {
				public = append(public, r)
			}
		case r.Phase == "device": // A legacy LAN full-tunnel rule is not a service.
			if d.Mode == "home" {
				public = append(public, r)
			}
		case d.Mode == "custom" && r.GroupRef == "general" && r.Phase == "normal":
			// General is the default path. Explicit service assignments win.
			continue
		case d.Mode == "home" || slices.Contains(d.Groups, r.GroupRef):
			public = append(public, r)
		}
	}
	last := Rule{ID: "device-default", SourceCIDRs: []string{d.Source}, Action: "block"}
	if d.Mode == "home" {
		last.Action = "direct"
	} else if slices.Contains(d.Groups, "general") {
		last.Action = "route"
		last.GroupRef = "general"
	}
	return append(append(append(block, corp...), public...), last)
}

func deviceEngineRules(m Model, protected map[string]string) ([]string, error) {
	var out []string
	for _, d := range m.Settings.Devices {
		rules := deviceRules(m, d)
		// Guard private destinations after explicit Cisco decisions. Unauthorised
		// sources may not tunnel to private addresses via a public DNS alias.
		guard := d.Peer != ""
		for _, r := range rules {
			isVPN := d.ViVPN != "" && r.GroupRef == d.ViVPN
			if guard && r.Action != "block" && !isVPN {
				out = append(out, "AND,((SRC-IP-CIDR,"+d.Source+"),("+privateMatcher()+")),REJECT")
				guard = false
			}
			if isVPN && protected[d.ViVPN] == "" {
				return nil, invalid("devices", "нет защиты ViVPN")
			}
			out = append(out, engineRule(r, protected[r.GroupRef]))
			if len(out) > 32768 {
				return nil, invalid("devices", "слишком много правил устройств")
			}
		}
	}
	return out, nil
}

func privateMatcher() string {
	var dst []string
	for _, cidr := range strings.Split(AWGPrivate, ",") {
		dst = append(dst, "(IP-CIDR,"+cidr+")")
	}
	return "OR,(" + strings.Join(dst, ",") + ")"
}
