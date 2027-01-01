package lab

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestHopGeneralPair(t *testing.T) {
	ed := feedEditor(t)
	allowed, _ := ed.binding.expectedExits()
	link := testLink("203.0.113.111")
	routes := HopRoutes{Hop: "hop-a", Link: link, Reverse: "reverse-c", ReturnLink: strings.Replace(link, ":443?", ":456?", 1), Exit: allowed[0]}
	next, err := ed.build(routes.change(5))
	if err != nil {
		t.Fatal(err)
	}
	p := PersistentBackend{binding: next.binding, settings: next.settings}
	gates := p.gates()
	if len(gates) != 2 || gates[0].id != "aitools" || gates[0].geo != nil || !slices.Equal(gates[0].ips, ed.binding.PriorityIPv4s) {
		t.Fatal("priority role changed")
	}
	main := gates[1]
	if main.id != "general" || main.geo.Strategy != "priority" || !slices.Equal(main.geo.Candidates, []string{routes.Hop, routes.Reverse}) || !slices.Equal(main.ips, []string{routes.Exit}) {
		t.Fatal("not an isolated pair")
	}
	if bytes.Contains(next.files["mihomo.yaml"], []byte("url-test")) || !bytes.Contains(next.files["mihomo.yaml"], []byte("warren-group-general")) {
		t.Fatal("unprotected automatic switching")
	}
}
func TestReverseSameExitFailover(t *testing.T) {
	now := time.Now()
	g, s := geoFixture(now)
	g.geo.Strategy = "priority"
	b, c := s.samples[0], s.samples[1]
	c.Country = b.Country
	c.IP = b.IP
	c.UDP = b.UDP
	step := func(want string, x ...geoSample) {
		t.Helper()
		before := s.selected
		s.samples = x
		s.acceptRound(g, x, now)
		s.selected = s.choose(g, now)
		s.applied(before, s.pathReason(g, before, now), nil)
		if s.selected.Exit != want {
			t.Fatalf("selected %s, expected %s", s.selected.Exit, want)
		}
	}
	step(b.Exit, b, c)
	b.MS = 1500
	step(b.Exit, b, c)
	missing := b
	missing.IP = ""
	missing.UDP = ""
	step("", missing, c)
	step(b.Exit, b, c)
	step("", missing, c)
	step(c.Exit, missing, c)
	step(c.Exit, b, c)
	step(c.Exit, b, c)
	if s.history.events[0].Kind != "switch" || s.history.events[0].From != b.Exit || s.history.events[0].To != c.Exit {
		t.Fatal("missed same-IP transition")
	}
	down := c
	down.IP = ""
	down.UDP = ""
	step("", missing, down)
	step("", missing, down)
	bad := c
	bad.Country = "FR"
	step("", missing, bad)
	bad = c
	bad.UDP = g.ips[1]
	step("", missing, bad)
	// B already completed probation before the shared outage. Only C
	// was actively withdrawn and still needs two successful samples.
	step(b.Exit, b, c)
	step(b.Exit, b, c)
}

func TestHopSelectionRequiresExactOpenGate(t *testing.T) {
	pair := HopRoutes{Hop: "b", Reverse: "c"}
	for _, c := range []struct {
		gate, now string
		all       []string
		want      string
	}{
		{"grp-general", "ep-b", []string{"ep-b", "ep-c"}, "b"},
		{"grp-general", "ep-c", []string{"ep-b", "ep-c"}, "c"},
		{"REJECT", "ep-c", []string{"ep-b", "ep-c"}, ""},
		{"grp-general", "ep-b", []string{"ep-c", "ep-b"}, ""},
		{"grp-general", "ep-c", []string{"ep-b", "ep-c", "DIRECT"}, ""},
		{"grp-general", "ep-d", []string{"ep-b", "ep-c"}, ""},
	} {
		choices := map[string]proxyChoice{"grp-general": {Now: c.now, All: c.all}, "warren-group-general": {Now: c.gate}}
		got, err := pair.selected(choices, "aitools")
		if got != c.want || (err == nil) != (c.want != "") {
			t.Fatalf("unexpected selection %q for %v", got, c)
		}
	}
}
