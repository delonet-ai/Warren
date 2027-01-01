package lab

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"warren/core/routing"
)

func TestDeviceAccessEdit(t *testing.T) {
	ed := feedEditor(t)
	src := ed.binding.Sources[0]
	v := routing.DeviceAccess{Source: src, Mode: "custom", Groups: []string{"general"}}
	next, e := ed.build(PanelChange{Sequence: 1, Device: &v})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = routing.ReopenSplit(next.prepared.WithGroupSettings(next.settings), next.files["mihomo.yaml"], next.binding.LANIP, next.binding.PriorityGroup, customIDs(next.binding, next.settings)...); e != nil {
		t.Fatal(e)
	}
	cfg := string(next.files["mihomo.yaml"])
	if !strings.Contains(cfg, "SRC-IP-CIDR,"+src+",grp-general") {
		t.Fatal("no managed catch-all")
	}
	got, e := next.prepared.Explain(routing.Query{Source: strings.TrimSuffix(src, "/32"), Interface: "br-lan", Domain: "example.org"})
	if e != nil || got.GroupRef != "general" {
		t.Fatal("explain disagrees", got, e)
	}
	if _, e = ed.build(PanelChange{Sequence: 2, Device: &routing.DeviceAccess{Source: src, Mode: "reset"}}); e != nil {
		t.Fatal(e)
	}
	if len(ed.model.Settings.Devices) != 0 {
		t.Fatal("override remains")
	}
	for _, change := range []routing.DeviceAccess{
		{Source: src, Mode: "custom", Groups: []string{"missing"}},
		{Source: src, Mode: "custom", Groups: []string{"general", "general"}},
		{Source: src, Mode: "custom", ViVPN: "general"},
		{Source: src, Mode: "custom", RainyDay: true},
		{Source: src, Mode: "custom", Resources: []string{"any"}},
		{Source: "192.0.2.43/32", Mode: "home"},
		{Source: src, Mode: "home", Groups: []string{"general"}},
	} {
		if _, e = feedEditor(t).build(PanelChange{Sequence: 2, Device: &change}); e == nil {
			t.Fatal("accepted", change)
		}
	}
}

func TestAWGDeviceIdentityAndVPN(t *testing.T) {
	ed := feedEditor(t)
	ed.binding.LANIP, ed.binding.LANPrefix = "192.168.1.1", "192.168.1.0/24"
	ed.binding.Sources = []string{"192.168.1.2/32"}
	ed.model.Settings.ManagedSources = ed.binding.Sources
	v := &routing.ViVPNPolicy{DNS: "10.0.0.1", Clients: []string{"192.168.1.2"}}
	op := routing.GroupChange{Op: "create", Name: new("Office"), ID: "office", Mode: "vivpn", ViVPN: v}
	_, e := ed.build(PanelChange{Sequence: 2, Routing: &routing.GroupChanges{Groups: []routing.GroupChange{op}, Assignments: []routing.Assignment{{ListRef: "proxy", GroupRef: "office"}}}})
	if e != nil {
		t.Fatal(e)
	}
	x := routing.DeviceAccess{Source: "172.27.86.2/32", Peer: strings.Repeat("a", 64), Mode: "custom", Groups: []string{"general"}, ViVPN: "office"}
	c := PanelChange{Sequence: 3, Device: &x}
	if ed.editDevice(c, nil) == nil {
		t.Fatal("unbound grant")
	}
	keys := map[string]string{x.Source: x.Peer}
	if e = ed.editDevice(c, keys); e != nil {
		t.Fatal(e)
	}
	y := x
	y.Source = "172.27.86.3/32"
	y.Peer = strings.Repeat("f", 64)
	y.ViVPN = ""
	keys[y.Source] = y.Peer
	if e = ed.editDevice(PanelChange{Sequence: 4, Device: &y}, keys); e != nil {
		t.Fatal(e)
	}
	off := routing.DeviceAccess{Source: ed.binding.Sources[0], Mode: "custom", Groups: []string{"general"}}
	next, e := ed.build(PanelChange{Sequence: 5, Device: &off})
	if e != nil {
		t.Fatal(e)
	}
	cfg := next.files["mihomo.yaml"]
	for _, tc := range []struct {
		dev           routing.DeviceAccess
		iface, target string
	}{{x, "awg0", "warren-group-office"}, {y, "awg0", "REJECT"}, {off, "br-lan", "REJECT"}} {
		condition := "AND,((SRC-IP-CIDR," + tc.dev.Source + "),(RULE-SET,lst-proxy))," + tc.target
		if pos := strings.Index(string(cfg), condition); pos < 0 || pos > strings.Index(string(cfg), "SRC-IP-CIDR,"+tc.dev.Source+",grp-general") {
			t.Fatal(condition)
		}
		got, e := next.prepared.Explain(routing.Query{Interface: tc.iface, Source: strings.TrimSuffix(tc.dev.Source, "/32"), Domain: "example.net"})
		if e != nil || tc.target == "REJECT" && got.Action != "block" || tc.target != "REJECT" && got.GroupRef != "office" {
			t.Fatal("access mismatch", got, e)
		}
	}
	if !slices.Equal(next.plan.Model.Settings.ManagedSources, ed.binding.Sources) {
		t.Fatal("expanded LAN")
	}
	original := bytes.Clone(cfg)
	bound, e := bindDevices(cfg, next.plan.Model.Settings.Devices, keys)
	if e != nil || !bytes.Equal(bound, original) {
		t.Fatal("unexpected change")
	}
	keys[x.Source] = strings.Repeat("b", 64)
	stale, e := bindDevices(cfg, next.plan.Model.Settings.Devices, keys)
	if e != nil || !bytes.Contains(stale, []byte("\"rules\":\n  - \"SRC-IP-CIDR,"+x.Source+",REJECT\"")) || !bytes.Equal(original, cfg) {
		t.Fatal("address reuse")
	}
}
