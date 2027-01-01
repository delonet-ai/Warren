package lab

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"
	"warren/core/routing"
)

func TestPathProfileRoundTrip(t *testing.T) {
	for _, order := range [][]string{{"reverse"}, {"direct", "reverse"}, {"reverse", "direct"}, {"reverse", "hop", "direct"}, {"hop", "reverse"}} {
		ed := feedEditor(t)
		exit := "203.0.113.25"
		link := testLink("203.0.113.111")
		routes := HopRoutes{Hop: "bridge-b", Reverse: "bridge-c", Direct: "main", Exit: exit, Link: link, ReturnLink: strings.Replace(link, ":443?", ":456?", 1), Order: order, AutoReturn: len(order) > 1}
		if _, _, err := ed.directPath("main", exit); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ed.directPath("ai-one", "203.0.113.26"); err == nil {
			t.Fatal("borrowed AItools")
		}
		if _, _, err := ed.directPath("main", "203.0.113.26"); err == nil {
			t.Fatal("wrong E")
		}
		next, err := ed.build(routes.change(5))
		if err != nil {
			t.Fatalf("%v: %v", order, err)
		}
		p := PersistentBackend{binding: next.binding, settings: next.settings}
		gates := p.gates()
		if len(gates) != 2 || gates[0].id != "aitools" || gates[0].geo != nil || gates[1].id != "general" || !slices.Equal(gates[1].geo.Candidates, routes.members()) {
			t.Fatal("changed scope")
		}
		pp := gates[1].geo.PathPolicy
		if pp == nil || pp.AutoReturn != routes.AutoReturn || pp.Paths[0].Kind != order[0] || pp.Paths[0].IPv4 != exit {
			t.Fatal("missing policy")
		}
		if bytes.Contains(pretty(next.Summary()), []byte(exit)) || !bytes.Contains(next.policy, []byte("path_policy")) {
			t.Fatal("public/private policy")
		}
		if bytes.Contains(next.files["mihomo.yaml"], []byte("url-test")) {
			t.Fatal("uncontrolled selector")
		}
		all := []string{}
		for _, id := range routes.members() {
			all = append(all, "ep-"+id)
		}
		selected, err := routes.selected(map[string]proxyChoice{"grp-general": {All: all, Now: all[0]}, "warren-group-general": {Now: "grp-general"}}, "aitools")
		if err != nil || selected != routes.members()[0] {
			t.Fatal("unexpected selection")
		}
	}
}

func TestVPSPathSelection(t *testing.T) {
	now := time.Now()
	g, s := geoFixture(now)
	direct, other := s.samples[0], s.samples[1]
	other.Country = "DE"
	reverse := direct
	reverse.Exit = "reverse"
	g.geo.Strategy = "priority"
	// Another VPS has a higher global priority than the same-IP backup.
	g.geo.Candidates = []string{direct.Exit, other.Exit, reverse.Exit}
	g.geo.PathPolicy = &routing.PathPolicy{Paths: []routing.ExitPath{
		{Endpoint: direct.Exit, Kind: "direct", IPv4: direct.IP},
		{Endpoint: other.Exit, Kind: "direct", IPv4: other.IP},
		{Endpoint: reverse.Exit, Kind: "reverse", IPv4: direct.IP},
	}}
	step := func(want string, values ...geoSample) {
		t.Helper()
		old := s.selected
		for i := range values {
			values[i].Checked = now
		}
		s.samples = values
		s.acceptRound(g, values, now)
		s.selected = s.choose(g, now)
		s.applied(old, s.pathReason(g, old, now), nil)
		if s.selected.Exit != want {
			t.Fatalf("got %q want %q", s.selected.Exit, want)
		}
		now = now.Add(time.Second)
	}
	down := direct
	down.IP = ""
	down.UDP = ""
	step(direct.Exit, other, reverse, direct)
	step("", down, other, reverse)
	step(direct.Exit, direct, other, reverse)
	step("", down, other, reverse)
	step(reverse.Exit, down, other, reverse)
	step(reverse.Exit, direct, other, reverse)
	now = now.Add(time.Minute)
	step(reverse.Exit, direct, other, reverse)
	g.geo.PathPolicy.AutoReturn = true
	step(reverse.Exit, direct, other, reverse)
	step(reverse.Exit, down, other, reverse)
	step(reverse.Exit, direct, other, reverse)
	now = now.Add(27 * time.Second)
	step(reverse.Exit, direct, other, reverse)
	now = now.Add(time.Second)
	step(direct.Exit, direct, other, reverse)
	wrong := reverse
	wrong.Checked = now
	wrong.IP = other.IP
	wrong.UDP = other.IP
	if wrong.reason(g, now) != "unapproved" {
		t.Fatal("unexpected IP accepted")
	}
	step("", down, other, wrong)
	step(other.Exit, down, other, wrong)
	step(other.Exit, direct, other, reverse)
	now = now.Add(time.Minute)
	step(other.Exit, direct, other, reverse)
	step("", down)
	step("", down)
}

func TestPathPolicyRejectsAmbiguousCatalog(t *testing.T) {
	for _, tc := range []string{"wrong-ip", "direct-via-bridge", "duplicate-method", "reordered", "dynamic", "latency", "missing"} {
		t.Run(tc, func(t *testing.T) {
			ed := feedEditor(t)
			r := HopRoutes{Hop: "bridge-b", Reverse: "bridge-c", Direct: "main", Exit: "203.0.113.25", ReturnLink: testLink("203.0.113.111"), Order: []string{"direct", "reverse"}}
			change := r.change(5)
			update := &change.Routing.Groups[0]
			paths := update.PathPolicy.Paths
			switch tc {
			case "wrong-ip":
				paths[1].IPv4 = "203.0.113.26"
			case "direct-via-bridge":
				paths[0].Kind = "hop"
				paths[1].Kind = "direct"
			case "duplicate-method":
				paths[0].Kind = "reverse"
			case "reordered":
				slices.Reverse(paths)
			case "dynamic":
				update.Geo = &routing.GeoFilter{Countries: []string{"DE"}, Catalog: true}
			case "latency":
				*update.Failover = "latency"
			case "missing":
				update.PathPolicy.Paths = paths[:1]
			}
			if _, err := ed.build(change); err == nil {
				t.Fatal("invalid assignment accepted")
			}
		})
	}
}

func TestIndependentHopEntries(t *testing.T) {
	const exit = "203.0.113.25"
	const first = "203.0.113.111"
	const second = "203.0.113.112"
	for _, tc := range []struct {
		name, entry   string
		chained, want bool
	}{
		{"distinct", second, false, true},
		{"same-host-other-port", first, false, false},
		{"different-transit", second, true, true},
		{"same-transit", first, true, false},
		{"exit-as-entry", exit, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ed := feedEditor(t)
			ids := []string{"primary-hop", "spare-hop"}
			strategy := "priority"
			paths := &routing.PathPolicy{Paths: []routing.ExitPath{
				{Endpoint: ids[0], Kind: "hop", IPv4: exit},
				{Endpoint: ids[1], Kind: "hop", IPv4: exit},
			}}
			entry := strings.Replace(testLink(tc.entry), ":443?", ":456?", 1)
			exits := []PanelExit{{ID: ids[0], Group: "catalog", Link: testLink(first)}}
			if tc.chained {
				exits = append(exits, PanelExit{ID: "relay", Group: "transit", Link: entry},
					PanelExit{ID: ids[1], Group: "catalog", Via: "relay", Link: strings.Replace(testLink(exit), ":443?", ":8443?", 1)})
			} else {
				exits = append(exits, PanelExit{ID: ids[1], Group: "catalog", Link: entry})
			}
			update := routing.GroupChange{Op: "update", ID: "general", Mode: "urltest", Members: ids, Failover: &strategy, PathPolicy: paths}
			next, err := ed.build(PanelChange{Sequence: 5, Exits: exits, Routing: &routing.GroupChanges{Groups: []routing.GroupChange{update}}})
			if !tc.want {
				if err == nil || !strings.Contains(err.Error(), "path_policy") {
					t.Fatalf("expected path rejection, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			p := PersistentBackend{binding: next.binding, settings: next.settings}
			gates := p.gates()
			if len(gates) != 2 || gates[0].id != "aitools" || gates[0].geo != nil || gates[1].id != "general" {
				t.Fatal("changed unrelated group")
			}
			g := gates[1]
			if !slices.Equal(g.geo.Candidates, ids) || g.geo.PathPolicy.Address(ids[0]) != exit || g.geo.PathPolicy.Address(ids[1]) != exit {
				t.Fatal("lost ordered paths")
			}
			now := time.Now()
			a := geoSample{Exit: ids[0], IP: exit, UDP: exit, Checked: now}
			b := a
			b.Exit = ids[1]
			s := geoState{selected: a}
			step := func(want string) {
				t.Helper()
				old := s.selected
				s.samples = []geoSample{a, b}
				s.acceptRound(g, s.samples, now)
				s.selected = s.choose(g, now)
				s.applied(old, s.pathReason(g, old, now), nil)
				if s.selected.Exit != want {
					t.Fatalf("selected %q, want %q", s.selected.Exit, want)
				}
			}
			a.IP = ""
			step("")
			step(b.Exit)
			a.IP = exit
			step(b.Exit)
			step(b.Exit)
			// Neither a missing transport nor another egress may open the gate.
			a.IP = ""
			b.UDP = ""
			step("")
			step("")
			b.IP, b.UDP = first, first
			step("")
		})
	}
}
