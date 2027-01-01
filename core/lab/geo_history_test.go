package lab

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"

	"warren/core/routing"
)

func TestGeoRetryBudget(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ip        string
		transient bool
		want      int
	}{
		{"timeout", "", true, 2}, {"invalid reply", "", false, 1}, {"unknown country", "203.0.113.9", false, 1}, {"observed IP", "203.0.113.9", true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			ip, _, retried := probeTransport(ctx, func(c context.Context) (string, string, bool) {
				calls++
				end, _ := c.Deadline()
				max, _ := ctx.Deadline()
				if end.After(max) || calls == 1 && end.Equal(max) {
					t.Fatal("deadline")
				}
				if calls == 1 {
					return tc.ip, "", tc.transient
				}
				return "203.0.113.10", "CH", false
			})
			if calls != tc.want || retried != (calls == 2) || retried && ip != "203.0.113.10" {
				t.Fatal("retry", calls, ip)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	calls := 0
	_, _, retried := probeTransport(ctx, func(context.Context) (string, string, bool) { calls++; cancel(); return "", "", true })
	if calls != 1 || retried {
		t.Fatal("retried cancellation")
	}
}
func TestGeoHistory(t *testing.T) {
	now := time.Now()
	g, s := geoFixture(now)
	dir := t.TempDir()
	s.history = loadGeoHistory(dir, g.id)
	s.samples[0].RetryUDP = true
	s.history.count(s.samples)
	if s.history.counters != (geoCounters{Checks: 2, Retries: 1, Recovered: 1}) {
		t.Fatal("counters")
	}
	if s.authorize(g, grant(s), now) != nil {
		t.Fatal("grant")
	}
	s.selected = s.choose(g, now)
	s.applied(geoSample{}, "", nil)
	if !s.history.granted {
		t.Fatal("not recorded")
	}
	b, e := os.ReadFile(s.history.path)
	if e != nil || bytes.Contains(b, []byte(s.nonce)) || bytes.Contains(b, []byte("203.0.")) {
		t.Fatal("history contains private fields or unavailable")
	}
	restored := loadGeoHistory(dir, g.id)
	if len(restored.events) != 2 || restored.events[0].Reason != "restart" || restored.granted {
		t.Fatal("restart")
	}
	old := s.selected
	s.samples[1].UDP = ""
	s.samples[1].RetryUDP = true
	s.history.count(s.samples[1:])
	why := s.leaseReason(g, now)
	s.selected = s.choose(g, now)
	s.applied(old, why, nil)
	events := s.history.events
	if events[0].Kind != "revoke" || events[0].Reason != "udp" || events[0].To != "de" || s.history.counters.Failed != 1 {
		t.Fatal(events)
	}
	for range 36 {
		s.history.record("opened", "restored", "", "de")
	}
	if h := loadGeoHistory(dir, g.id); len(h.events) != geoHistorySize {
		t.Fatal("unbounded journal")
	}
}
func TestGeoFailureReasons(t *testing.T) {
	now := time.Now()
	for _, reason := range []string{"expired", "udp", "tcp", "manual", "ip_changed", "country_changed", "guard_lost", "mismatch", "stale"} {
		g, s := geoFixture(now)
		if s.authorize(g, grant(s), now) != nil {
			t.Fatal("grant")
		}
		v := &s.samples[1]
		switch reason {
		case "expired":
			s.lease.Until = now
		case "udp":
			v.UDP = ""
		case "tcp":
			v.IP = ""
		case "manual":
			s.lease = nil
		case "ip_changed":
			v.IP = "203.0.113.12"
			v.UDP = v.IP
		case "country_changed":
			v.Country = "FR"
		case "guard_lost":
			s.guard = &geoGuard{done: make(chan struct{})}
			close(s.guard.done)
		case "mismatch":
			v.UDP = "203.0.113.12"
		case "stale":
			v.Checked = now.Add(-geoFresh)
		}
		if got := s.leaseReason(g, now); got != reason {
			t.Fatal(reason, got)
		}
	}
}
func TestGeoPanelConflictHints(t *testing.T) {
	for _, op := range []routing.GroupChange{{ID: "chat", Op: "delete"}, {ID: "chat", Op: "update", Members: []string{"de"}}} {
		ed := feedEditor(t)
		if _, err := ed.build(catalogChange(4)); err != nil {
			t.Fatal(err)
		}
		_, err := ed.build(PanelChange{Sequence: 5, Routing: &routing.GroupChanges{Groups: []routing.GroupChange{op}}})
		if routing.GroupConflictHint(err) == "" {
			t.Fatal("no hint", err)
		}
	}
	if routing.GroupConflictHint(failure(3, "untrusted error")) != "" {
		t.Fatal("arbitrary conflict disclosed")
	}
}
