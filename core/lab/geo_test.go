package lab

import (
	"bytes"
	"encoding/json"
	"io"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"warren/core/routing"
	"warren/core/state"
)

func geoChange(seq uint64) PanelChange {
	c := catalogChange(seq)
	g := &c.Routing.Groups[0]
	g.Mode = "urltest"
	g.Allowed = append(g.Allowed, "203.0.113.32")
	g.Geo = &routing.GeoFilter{Countries: []string{"DE"}, Catalog: true}
	return c
}

func TestGeoCatalog(t *testing.T) {
	ed := feedEditor(t)
	next, e := ed.build(geoChange(4))
	if e != nil {
		t.Fatal(e)
	}
	var geo *routing.GeoPolicy
	for _, g := range next.settings {
		if g.ID == "video" {
			geo = g.Geo
		}
	}
	if geo == nil || !geo.Auto || !slices.Equal(geo.Candidates, []string{"de", "spare"}) || !bytes.Contains(routing.ManagedListeners("general", "aitools", next.settings), []byte("geo-udp-spare")) {
		t.Fatal("candidate set", geo)
	}
	next, e = ed.build(PanelChange{Sequence: 5, Exits: []PanelExit{{ID: "added", Group: "catalog", Link: testLink("203.0.113.33")}}})
	if e != nil {
		t.Fatal(e)
	}
	for _, g := range next.settings {
		if g.ID == "video" && !slices.Equal(g.Geo.Candidates, []string{"de", "added", "spare"}) {
			t.Fatal("stale catalog")
		}
	}
	for _, codes := range [][]string{{"XX"}, {"UK"}, {"DE", "DE"}, {"de"}, {}} {
		c := geoChange(4)
		c.Routing.Groups[0].Geo.Countries = codes
		if _, e := feedEditor(t).build(c); e == nil {
			t.Fatal(codes)
		}
	}
}

func geoFixture(now time.Time) (groupGate, *geoState) {
	ips := []string{"203.0.113.30", "203.0.113.32"}
	g := groupGate{id: "video", name: "warren-group-video", ips: ips, geo: &routing.GeoPolicy{GeoFilterConfig: routing.GeoFilter{Countries: []string{"DE"}}, Auto: true, Candidates: []string{"de", "spare"}}}
	s := &geoState{samples: []geoSample{{Exit: "de", IP: ips[0], UDP: ips[0], Country: "DE", MS: 80, Checked: now}, {Exit: "spare", IP: ips[1], UDP: ips[1], Country: "CH", MS: 10, Checked: now}}}
	s.rotate()
	return g, s
}
func grant(s *geoState) geoAction {
	v := s.samples[1]
	return geoAction{Group: "video", Nonce: s.nonce, Exit: v.Exit, IP: v.IP, Country: v.Country, Minutes: 5}
}
func TestGeoDecision(t *testing.T) {
	now := time.Now()
	g, s := geoFixture(now)
	if s.choose(g, now).Exit != "de" {
		t.Fatal("foreign fast path")
	}
	s.samples[1].Country = "DE"
	if s.choose(g, now).Exit != "spare" {
		t.Fatal("automatic selection")
	}
	g.geo.Auto = false
	if s.choose(g, now).Exit != "de" {
		t.Fatal("manual pin")
	}
	g.geo.Auto = true
	s.samples[1].Country = "CH"
	a := grant(s)
	if s.authorize(g, a, now) != nil || s.choose(g, now).Exit != "spare" || s.authorize(g, grant(s), now) == nil {
		t.Fatal("grant or extension")
	}
	until := s.lease.Until
	for i := range s.samples {
		s.samples[i].Checked = until.Add(-time.Second)
	}
	if s.choose(g, until).Exit != "de" || s.lease != nil || s.authorize(g, a, until) == nil {
		t.Fatal("expired grant")
	}
	if s.authorize(g, grant(s), until) != nil {
		t.Fatal("new grant")
	}
	s.samples[1].Country = "FR"
	if s.choose(g, until).Exit != "de" || s.lease != nil {
		t.Fatal("country drift")
	}
	s.samples[1].Country = ""
	a = grant(s)
	if s.authorize(g, a, until) == nil {
		t.Fatal("unknown country")
	}
	a.Unknown = true
	if s.authorize(g, a, until) != nil || s.authorize(g, geoAction{Group: g.id, Revoke: true, Nonce: s.nonce}, until) != nil || s.lease != nil {
		t.Fatal("early revoke")
	}
	for _, reason := range []string{"mismatch", "stale", "udp", "tcp", "unapproved"} {
		g, s := geoFixture(now)
		s.samples[0].IP = ""
		v := &s.samples[1]
		switch reason {
		case "mismatch":
			v.UDP = g.ips[0]
		case "stale":
			v.Checked = now.Add(-geoFresh)
		case "udp":
			v.UDP = ""
		case "tcp":
			v.IP = ""
		case "unapproved":
			v.IP = "203.0.113.70"
			v.UDP = v.IP
		}
		if v.reason(g, now) != reason || s.authorize(g, grant(s), now) == nil || s.choose(g, now).Exit != "" {
			t.Fatal(reason)
		}
	}
}

func TestGeoParsers(t *testing.T) {
	const ip = "203.0.113.30"
	if addr, c := traceCountry("colo=LHR\nip=" + ip + "\nloc=DE\n"); addr != ip || c != "DE" {
		t.Fatal(addr, c)
	}
	if addr, c := traceCountry("ip=" + ip + "\nloc=XX"); addr != ip || c != "" {
		t.Fatal("unknown")
	}
	if addr, _ := traceCountry("ip=" + ip + "\nloc=DE\nloc=CH"); addr != "" {
		t.Fatal("ambiguous")
	}
	answer := []byte("\x00\x07\x81\x80\x00\x01\x00\x01\x00\x00\x00\x00" + whoQuestion + "\xc0\x0c\x00\x10\x00\x03\x00\x00\x00\x00\x00\x0d\x0c" + ip)
	if udpAddress(answer, 7) != ip || udpAddress(answer, 8) != "" {
		t.Fatal("udp identity")
	}
	for i := range answer {
		if udpAddress(answer[:i], 7) != "" {
			t.Fatal(i)
		}
	}
}

func testGeoSelector(t *testing.T, home string) {
	now := time.Now()
	g, s := geoFixture(now)
	if e := s.authorize(g, grant(s), now); e != nil {
		t.Fatal(e)
	}
	if e := s.apply(g, home, now, true); e != nil {
		t.Fatal(e)
	}
	socket := filepath.Join(home, "run/controller.sock")
	if proxySnapshot(socket)["grp-video"].Now != "ep-spare" {
		t.Fatal("grant not pinned")
	}
	s.lease.Until = time.Now()
	if e := s.apply(g, home, time.Now(), false); e != nil {
		t.Fatal(e)
	}
	if proxySnapshot(socket)["grp-video"].Now != "ep-de" || s.lease != nil {
		t.Fatal("expiry")
	}
	if h := s.history.events; len(h) != 2 || h[0].Kind != "revoke" || h[0].Reason != "expired" || h[1].Kind != "grant" {
		t.Fatal(h)
	}
	s.samples = nil
	if e := s.apply(g, home, time.Now(), false); e != nil {
		t.Fatal(e)
	}
	if v, e := g.selection(home); e != nil || v != "REJECT" {
		t.Fatal("no permitted country", e)
	}
}

func testGeoGuard(t *testing.T, p *PersistentBackend, st *state.Store, r state.Record) {
	home := filepath.Join(p.work, r.Active)
	g, s := geoFixture(time.Now())
	s.pid, s.generation, s.sequence = 12345, r.Active, r.Sequence
	loop := supervisorState{initialized: true, generation: r.Active, pid: s.pid, extra: map[string]*gateLoop{"video": {geo: s}}}
	commands := make(chan geoCommand)
	server, e := p.geoServer(commands)
	if e != nil {
		t.Fatal(e)
	}
	defer server.Close()
	go func() {
		select {
		case cmd := <-commands:
			cmd.reply <- p.handleGeo(st, &loop, cmd)
		case <-t.Context().Done():
		}
	}()
	report, e := p.geoCall(geoRequest{Sequence: r.Sequence})
	if e != nil || len(report.Groups["video"].Samples) != 2 || report.Groups["video"].Samples[1].Reason != "country" {
		t.Fatal("private report", e)
	}
	stale := p.handleGeo(st, &loop, geoCommand{ctx: t.Context(), request: geoRequest{Sequence: r.Sequence - 1}})
	if stale.Error == "" {
		t.Fatal("stale status")
	}
	for _, mode := range []string{"disarm", "disconnect", "timeout"} {
		if e := g.set(home, true); e != nil {
			t.Fatal(e)
		}
		input, writer := io.Pipe()
		ready, output := io.Pipe()
		done := make(chan error, 1)
		go func() { done <- p.GeoGuard(input, output); output.Close(); input.Close() }()
		ttl := time.Minute
		if mode == "timeout" {
			ttl = 100 * time.Millisecond
		}
		if e := json.NewEncoder(writer).Encode(guardRequest{r.Active, g.id, s.pid, ttl}); e != nil {
			t.Fatal(e)
		}
		var ack [1]byte
		if _, e := io.ReadFull(ready, ack[:]); e != nil || ack[0] != 'R' {
			t.Fatal("guard handshake", <-done)
		}
		want := "REJECT"
		switch mode {
		case "disarm":
			want = "grp-video"
			writer.Write([]byte("D"))
		case "disconnect":
			writer.Close()
		}
		if e := <-done; e != nil {
			t.Fatal(e)
		}
		writer.Close()
		ready.Close()
		if v, e := g.selection(home); e != nil || v != want {
			t.Fatal(mode, v, e)
		}
	}
}

func TestGeoIndependentCountries(t *testing.T) {
	ed := feedEditor(t)
	change := geoChange(4)
	groups := change.Routing
	groups.Groups[1].Geo = &routing.GeoFilter{Countries: []string{"CH"}}
	groups.Groups = append(groups.Groups, routing.GroupChange{ID: ed.binding.PriorityGroup, Op: "update", Mode: "urltest", Geo: &routing.GeoFilter{Countries: []string{"KZ"}}})
	change.Groups = []PanelGroup{{Group: "ai", Allowed: []string{"203.0.113.26"}}}
	next, e := ed.build(change)
	if e != nil {
		t.Fatal(e)
	}
	backend := PersistentBackend{binding: next.binding, settings: next.settings}
	expected := map[string]string{next.binding.PriorityGroup: "KZ", "video": "DE", "chat": "CH"}
	seen := map[int]bool{}
	for _, gate := range backend.gates() {
		if gate.geo == nil || !slices.Equal(gate.geo.GeoFilterConfig.Countries, []string{expected[gate.id]}) {
			t.Fatal("lost filter", gate.id)
		}
		for _, id := range gate.geo.Candidates {
			port := gate.ports[id]
			if port == 0 || seen[port] {
				t.Fatal("shared probe")
			}
			seen[port] = true
		}
		delete(expected, gate.id)
	}
	if len(expected) != 0 || len(seen) != 4 {
		t.Fatal("missing group")
	}
	filter := &routing.GeoFilter{Countries: []string{}}
	cleared, e := ed.build(PanelChange{Sequence: 5, Routing: &routing.GroupChanges{Groups: []routing.GroupChange{{ID: "video", Op: "update", Geo: filter}}}})
	if e != nil {
		t.Fatal(e)
	}
	if len(routing.GeoPorts(cleared.settings)) != 2 {
		t.Fatal("clearing one group affected others")
	}
	groups.Groups[2].Geo.Catalog = true
	if _, e = feedEditor(t).build(change); e == nil {
		t.Fatal("ambiguous free exit")
	}
}

func TestGeoNoImplicitOverrides(t *testing.T) {
	now := time.Now()
	for _, alter := range []func(*geoAction){
		func(a *geoAction) { a.Group = "chat" }, func(a *geoAction) { a.Minutes = 600 },
		func(a *geoAction) { a.IP = "203.0.113.99" }, func(a *geoAction) { a.Exit = "de" },
		func(a *geoAction) { a.Country = "DE" }, func(a *geoAction) { a.Nonce = "" },
	} {
		g, s := geoFixture(now)
		a := grant(s)
		alter(&a)
		if s.authorize(g, a, now) == nil {
			t.Fatal("unexpected grant")
		}
	}
	g, s := geoFixture(now)
	if e := s.authorize(g, grant(s), now); e != nil {
		t.Fatal(e)
	}
	s.samples[1].IP = "203.0.113.77"
	s.samples[1].UDP = s.samples[1].IP
	g.ips = append(g.ips, s.samples[1].IP)
	if s.choose(g, now).Exit != "de" || s.lease != nil {
		t.Fatal("grant followed a changed IP")
	}
}
