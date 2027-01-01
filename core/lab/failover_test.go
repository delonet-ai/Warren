package lab

import (
	"bytes"
	"testing"
	"time"

	"warren/core/routing"
)

func TestFailoverGeneral(t *testing.T) {
	for _, strategy := range []string{"priority", "latency", "bogus"} {
		ed := feedEditor(t)
		s, err := ed.build(PanelChange{Sequence: 4, Routing: &routing.GroupChanges{Groups: []routing.GroupChange{{ID: "general", Op: "update", Mode: "urltest", Failover: &strategy}}}})
		if strategy == "bogus" {
			if err == nil {
				t.Fatal("invalid mode")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		raw := s.files["mihomo.yaml"]
		if !bytes.Contains(raw, []byte("RULE-SET,lst-proxy,warren-group-general")) || bytes.Contains(raw, []byte("url-test")) || !bytes.Contains(raw, []byte("RULE-SET,lst-ai-domains,warren-priority")) {
			t.Fatal("unprotected routes")
		}
		p := PersistentBackend{binding: s.binding, settings: s.settings}
		gates := p.gates()
		if len(gates) != 2 || gates[0].geo != nil || gates[1].geo.Strategy != strategy || len(gates[1].ips) != 1 {
			t.Fatal("changed another policy")
		}
		if _, err = routing.ReopenSplit(s.prepared, raw, s.binding.LANIP, s.binding.PriorityGroup, customIDs(s.binding, s.settings)...); err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(routing.ManagedListeners("general", "aitools", s.settings), []byte("8.8.8.8:443")) {
			t.Fatal("no independent control")
		}
		old, err := ed.build(PanelChange{Sequence: 5, Routing: &routing.GroupChanges{Groups: []routing.GroupChange{{ID: "general", Op: "update", Mode: "select", Failover: new("")}}}})
		if err != nil || bytes.Contains(old.files["mihomo.yaml"], []byte("warren-group-general")) {
			t.Fatal("disable", err)
		}
	}
}

func TestFailoverConfirmation(t *testing.T) {
	now := time.Now()
	g, s := geoFixture(now)
	g.geo.Strategy = "priority"
	a, b := s.samples[0], s.samples[1]
	b.Country = "DE"
	step := func(want string, x ...geoSample) {
		t.Helper()
		s.samples = x
		old := s.selected
		s.acceptRound(g, x, now)
		s.selected = s.choose(g, now)
		s.applied(old, s.pathReason(g, old, now), nil)
		if s.selected.Exit != want {
			t.Fatalf("want %q, got %q", want, s.selected.Exit)
		}
	}
	s.failover.full = true
	step("de", a, b)
	slow := a
	slow.MS = 1500
	step("de", slow, b)
	lost := a
	lost.UDP = ""
	step("", lost, b)
	if !s.failover.confirming {
		t.Fatal("skipped confirmation")
	}
	step("de", a, b)
	step("", lost, b)
	step("spare", lost, b)
	if s.history.events[0].Kind != "switch" || s.history.events[0].Reason != "udp" {
		t.Fatal("switch not recorded")
	}
	step("spare", a, b)
	step("spare", a, b)
	b.IP = ""
	step("", a, b)
	step("de", a, b)
	bad := a
	bad.UDP = b.UDP
	step("", bad, b)
	if s.failover.confirming {
		t.Fatal("policy failure delayed")
	}
}

func TestFailoverRating(t *testing.T) {
	now := time.Now()
	g, s := geoFixture(now)
	g.geo.Strategy = "latency"
	s.samples[1].Country = "DE"
	s.failover.full = true
	s.acceptRound(g, s.samples, now)
	if s.choose(g, now).Exit != "spare" {
		t.Fatal("cold ranking")
	}
	s.samples[0].MS = 1
	s.acceptRound(g, s.samples, now.Add(time.Minute))
	if s.choose(g, now).Exit != "spare" {
		t.Fatal("rating changed too early")
	}
	s.selected = s.samples[1]
	now = now.Add(ratingInterval)
	for i := range s.samples {
		s.samples[i].Checked = now
	}
	s.acceptRound(g, s.samples, now)
	if s.choose(g, now).Exit != "spare" {
		t.Fatal("preempted live path")
	}
	s.selected = geoSample{}
	if s.choose(g, now).Exit != "de" {
		t.Fatal("stale ranking")
	}
	if s.choose(g, now.Add(geoFresh)).Exit != "" {
		t.Fatal("old data admitted")
	}
}

func TestFailoverBriefReset(t *testing.T) {
	g, s := geoFixture(time.Now())
	const window = 80 * time.Millisecond
	start := time.Now()
	calls := 0
	v := confirmPath(g, window, func(limit time.Duration) geoSample {
		calls++
		a := s.samples[0]
		if time.Since(start) < window/3 {
			a.IP = ""
		}
		if limit > window || limit <= 0 {
			t.Fatal("unbounded confirmation")
		}
		return a
	})
	if calls != 2 || v.IP == "" || !v.RetryTCP {
		t.Fatal("reset became a switch", calls)
	}
	calls = 0
	v = confirmPath(g, window, func(time.Duration) geoSample { calls++; a := s.samples[0]; a.UDP = s.samples[1].IP; return a })
	if calls != 1 || v.reason(g, time.Now()) != "mismatch" {
		t.Fatal("replaced mismatch")
	}
}

func TestFailoverReceiptAfterTick(t *testing.T) {
	now := time.Now()
	g, s := geoFixture(now)
	g.geo.Strategy = "priority"
	active := s.samples[0]
	s.selected = active
	tick := now.Add(-time.Second)
	lost := active
	lost.IP = ""
	s.receiveRound(g, []geoSample{lost}, tick)
	if !s.failover.confirming || s.failover.suspect != "tcp" {
		t.Fatal("fresh failure treated as stale")
	}
	s.selected = geoSample{}
	got := s.receiveRound(g, []geoSample{active}, tick)
	if s.choose(g, got).Exit != active.Exit || s.failover.probation[active.Exit] != 0 {
		t.Fatal("fresh recovery incorrectly quarantined")
	}
	active.Checked = now.Add(time.Hour)
	got = s.receiveRound(g, []geoSample{active}, tick)
	if s.choose(g, got).Exit != "" {
		t.Fatal("future sample trusted")
	}
}
