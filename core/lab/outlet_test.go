package lab

import (
	"strings"
	"testing"
	"warren/core/routing"
)

func TestDependentOutlets(t *testing.T) {
	for _, mode := range []string{"follow", "vivpn"} {
		t.Run(mode, func(t *testing.T) {
			ed := feedEditor(t)
			name := "Second"
			op := routing.GroupChange{Op: "create", ID: "second", Mode: mode, Name: &name}
			allowed, _ := ed.binding.expectedExits()
			link := testLink("203.0.113.111")
			routes := HopRoutes{Hop: "hop-a", Link: link, Reverse: "reverse-c", ReturnLink: strings.Replace(link, ":443?", ":456?", 1), Exit: allowed[0]}
			c := routes.change(5)
			if mode == "vivpn" {
				ed.binding.LANIP = "192.168.1.1"
				ed.binding.LANPrefix = "192.168.1.0/24"
				ed.binding.Sources = []string{"192.168.1.2/32"}
				ed.model.Settings.ManagedSources = ed.binding.Sources
				op.ViVPN = &routing.ViVPNPolicy{Clients: []string{"192.168.1.2"}, DNS: "10.11.1.1"}
			}
			c.Routing.Groups = append(c.Routing.Groups, op)
			c.Routing.Assignments = []routing.Assignment{{ListRef: "proxy", GroupRef: "second"}}
			next, e := ed.build(c)
			if e != nil {
				t.Fatal(e)
			}
			cfg := string(next.files["mihomo.yaml"])
			extra := customIDs(next.binding, next.settings)
			if _, e = routing.ReopenSplit(next.prepared, next.files["mihomo.yaml"], next.binding.LANIP, next.binding.PriorityGroup, extra...); e != nil {
				t.Fatal(e)
			}
			if mode == "follow" {
				if !strings.Contains(cfg, "RULE-SET,lst-proxy,grp-second") || strings.Count(cfg, "warren-group-general") < 2 || len(extra) != 1 {
					t.Fatal("missing parent gate")
				}
			} else {
				for _, s := range []string{"vivpn0", "10.11.1.1:53#warren-group-second", "SRC-IP-CIDR,192.168.1.2/32", "RULE-SET,lst-proxy,REJECT"} {
					if !strings.Contains(cfg, s) {
						t.Errorf("missing %s", s)
					}
				}
				if strings.Contains(string(routing.ManagedListeners("general", "aitools", next.settings, extra...)), "grp-second") {
					t.Fatal("exposed a local bypass")
				}
			}
		})
	}
}

func TestOutletRestrictions(t *testing.T) {
	for _, tc := range []struct{ id, mode, src, dns string }{
		{"aitools", "follow", "", ""}, {"general", "follow", "", ""},
		{"office", "vivpn", "192.168.1.5", "10.0.1.2"},
		{"office", "vivpn", "192.168.1.2", "8.8.8.8"},
	} {
		ed := feedEditor(t)
		ed.binding.LANIP = "192.168.1.1"
		ed.binding.LANPrefix = "192.168.1.0/24"
		ed.binding.Sources = []string{"192.168.1.2/32"}
		ed.model.Settings.ManagedSources = ed.binding.Sources
		op := routing.GroupChange{Op: "update", ID: tc.id, Mode: tc.mode}
		if tc.mode == "vivpn" {
			op.Op = "create"
			op.Name = new("Office")
			op.ViVPN = &routing.ViVPNPolicy{Clients: []string{tc.src}, DNS: tc.dns}
		}
		if _, e := ed.build(PanelChange{Routing: &routing.GroupChanges{Groups: []routing.GroupChange{op}}}); e == nil {
			t.Fatal("invalid outlet accepted", tc)
		}
	}
}

func TestVPNExactOverDirect(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		ed := feedEditor(t)
		ed.binding.LANIP = "192.168.1.1"
		ed.binding.LANPrefix = "192.168.1.0/24"
		ed.binding.Sources = []string{"192.168.1.2/32"}
		ed.model.Settings.ManagedSources = ed.binding.Sources
		op := routing.GroupChange{Op: "create", Name: new("Intranet"), ID: "work", Mode: "vivpn", ViVPN: &routing.ViVPNPolicy{Clients: []string{"192.168.1.2"}, DNS: "10.0.0.1", OverrideDirect: enabled}}
		c := PanelChange{Sequence: 12, Lists: []PanelList{{"office", "domain-exact", "normal", "create", "work.example.test\nlocked.example.test"}, {"local", "domain-suffix", "exclusion", "create", "example.test"}, {"ban", "domain-exact", "block", "create", "locked.example.test"}}, Routing: &routing.GroupChanges{Groups: []routing.GroupChange{op}, Assignments: []routing.Assignment{{ListRef: "office", GroupRef: "work"}}}}
		next, e := ed.build(c)
		if e != nil {
			t.Fatal(e)
		}
		want := "direct"
		if enabled {
			want = "route"
		}
		for name, action := range map[string]string{"work": want, "locked": "block", "www": "direct", "sub.work": "direct"} {
			v, e := next.prepared.Explain(routing.Query{Source: "192.168.1.2", Interface: "br-lan", Domain: name + ".example.test"})
			if e != nil || v.Action != action {
				t.Fatal(name, v, e)
			}
		}
		cfg := string(next.files["mihomo.yaml"])
		if strings.Contains(cfg, "RULE-SET,lst-office,fake-ip") != enabled || enabled && !strings.Contains(cfg, "RULE-SET,lst-local,real-ip") {
			t.Fatal("DNS precedence")
		}
	}
}
