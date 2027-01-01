package lab

import (
	"context"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
	"warren/core/routing"
	"warren/core/state"
)

// The plugin owns its lease, routes and firewall. Check the original client
// ACL before proxying since the tunnel sees locally originated packets.
func checkViVPN(v *routing.ViVPNPolicy) error {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	bad := failure(4, "ViVPN не подтвердил сессию, DNS или доступ клиента")
	// A missing lease already means REJECT. Avoid competing with the
	// authentication and shutdown RPCs for the Cisco CLI in this case.
	if _, owned := os.Stat("/etc/warren/vivpn/.owned"); owned == nil {
		if !slices.Contains(currentVPNDNS(), v.DNS) {
			return bad
		}
	}
	for _, ip := range v.Clients {
		if exec.CommandContext(ctx, "/usr/sbin/nft", "get", "element", "inet", "vivpn_cisco_pilot", "clients", "{", ip, "}").Run() != nil {
			return bad
		}
	}
	state, e := exec.CommandContext(ctx, "/usr/bin/vivpn", "state").Output()
	if e != nil || strings.TrimSpace(string(state)) != "up" {
		return bad
	}
	for set, value := range map[string]string{"active": "\"vivpn0\"", "corporate": v.DNS} {
		if exec.CommandContext(ctx, "/usr/sbin/nft", "get", "element", "inet", "vivpn_cisco_pilot", set, "{", value, "}").Run() != nil {
			return bad
		}
	}
	return nil
}

// Supply the Cisco lease with a snapshot of managed LAN clients. Only fixed
// device addresses are accepted. Per-group ACL can restrict these further.
func ViVPNClients(w io.Writer) error {
	s, _, e := OpenPersistent(PersistentRoot)
	if e != nil {
		return e
	}
	snap, e := s.Status()
	if e != nil {
		return e
	}
	r := snap.Record
	bad := failure(4, "не задан управляемый клиент ViVPN")
	if !r.Enabled || r.Pending != nil || r.Active == "" || r.Active != r.Desired {
		return bad
	}
	plan, _, _, e := s.PanelPlan(r, false)
	if e != nil {
		return e
	}
	var ips []string
	for _, src := range plan.Model.Settings.ManagedSources {
		ip, e := netip.ParsePrefix(src)
		if e != nil || !ip.Addr().Is4() || !ip.Addr().IsPrivate() || ip.Bits() != 32 {
			return bad
		}
		ips = append(ips, ip.Addr().String())
	}
	if len(ips) == 0 || len(ips) > 64 {
		return bad
	}
	_, e = io.WriteString(w, strings.Join(ips, ", "))
	return e
}

func currentVPNDNS() []string {
	if _, err := os.Stat("/var/run/warren-vivpn-net/ready"); err != nil {
		return nil
	}
	b, e := os.ReadFile("/var/run/warren-vivpn-net/dns")
	if e != nil || len(b) > 256 {
		return nil
	}
	servers := strings.Fields(strings.ReplaceAll(string(b), "|", " "))
	for _, s := range servers {
		ip, err := netip.ParseAddr(s)
		if err != nil || !ip.Is4() || ip.As4()[0] != 10 {
			return nil
		}
	}
	return servers
}

// ViVPNBootReady requires the actual guarded generation. An installed plugin
// or an unused group alone is not consent to log into the corporate network.
func ViVPNBootReady() bool {
	s, p, err := OpenPersistent(PersistentRoot)
	if err != nil {
		return false
	}
	raw, err := p.RuntimeStatus(s)
	if err != nil {
		return false
	}
	facts := raw.(map[string]any)
	for _, key := range []string{"wan_up", "runtime_healthy", "engine_ready", "guard_present", "capture_present", "boot_protection_valid"} {
		if facts[key] != true {
			return false
		}
	}
	r := facts["recorded_state"].(state.Record)
	if !r.Enabled || r.Pending != nil || r.Active == "" || r.Active != r.Desired {
		return false
	}
	plan, _, _, err := s.PanelPlan(r, false)
	if err != nil {
		return false
	}
	gates, _ := facts["group_gates"].(map[string]string)
	for _, g := range plan.Model.Groups {
		if g.Mode == "vivpn" && gates[g.ID] == "blocked" {
			return slices.ContainsFunc(plan.Model.Rules, func(rule routing.Rule) bool { return rule.GroupRef == g.ID })
		}
	}
	return false
}
