package lab

import (
	"encoding/json"
	"path/filepath"
	"time"
)

// Counters last for one supervised policy. History is bounded per group in
// the installation's private tmpfs directory and survives supervisor restart.
// No observed addresses, nonces, raw errors, destinations or grant data.
type geoCounters struct {
	Checks    uint64 `json:"checks"`
	Retries   uint64 `json:"retries"`
	Recovered uint64 `json:"recovered"`
	Failed    uint64 `json:"failed"`
}
type geoEvent struct {
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"`
	Reason string    `json:"reason"`
	From   string    `json:"from,omitempty"`
	To     string    `json:"to,omitempty"`
}

const geoHistorySize = 24

type geoHistory struct {
	path     string
	events   []geoEvent
	counters geoCounters
	granted  bool
	observed bool
	blocked  string
	unsaved  bool
}

func loadGeoHistory(dir, id string) geoHistory {
	h := geoHistory{path: filepath.Join(dir, "geo-"+id+".json")}
	var entries []geoEvent
	if b, e := privateFile(h.path, 16384); e == nil && json.Unmarshal(b, &entries) == nil && len(entries) <= geoHistorySize {
		h.events = entries
		// A grant is logged only after the verified selector opens. An unpaired
		// grant means that the previous process did not complete a normal revoke.
		if len(entries) > 0 && entries[0].Kind == "grant" {
			h.record("revoke", "restart", entries[0].To, "")
		}
	}
	return h
}

func (h *geoHistory) record(kind, reason, from, to string) {
	h.events = append([]geoEvent{{time.Now().UTC(), kind, reason, from, to}}, h.events...)
	if len(h.events) > geoHistorySize {
		h.events = h.events[:geoHistorySize]
	}
	if h.path != "" {
		b, e := json.Marshal(h.events)
		h.unsaved = e != nil || atomicPrivate(h.path, b) != nil
	}
}
func (h *geoHistory) count(samples []geoSample) {
	for _, v := range samples {
		h.counters.Checks++
		retried := v.RetryTCP || v.RetryUDP
		if retried {
			h.counters.Retries++
		}
		if v.IP == "" || v.UDP == "" {
			h.counters.Failed++
		} else if retried {
			h.counters.Recovered++
		}
	}
}

// Report why the previous identity can no longer carry traffic, prioritizing
// missing replies and disagreement over derived changes of country/address.
func (s *geoState) pathReason(g groupGate, old geoSample, now time.Time) string {
	for _, v := range s.samples {
		if old.Exit != "" && v.Exit != old.Exit {
			continue
		}
		reason := v.reason(g, now)
		switch reason {
		case "tcp", "udp", "stale", "mismatch":
			return reason
		}
		if old.Exit != "" {
			if old.IP != v.IP {
				return "ip_changed"
			}
			if old.Country != v.Country {
				return "country_changed"
			}
		}
		return reason
	}
	return "missing"
}
func (s *geoState) leaseReason(g groupGate, now time.Time) string {
	l := s.lease
	if l == nil {
		return "manual"
	}
	if !now.Before(l.Until) {
		return "expired"
	}
	if s.guardLost() {
		if l.Until.Sub(now) <= 2*time.Second {
			return "expired"
		}
		return "guard_lost"
	}
	return s.pathReason(g, geoSample{Exit: l.Exit, IP: l.IP, Country: l.Country}, now)
}

func (s *geoState) applied(old geoSample, reason string, err error) {
	h := &s.history
	current := s.selected.Exit
	switch {
	case err != nil:
		h.record("error", "controller", old.Exit, "")
	case h.granted && s.lease == nil:
		h.record("revoke", reason, old.Exit, current)
	case !h.granted && s.lease != nil && current != "":
		h.record("grant", "manual", old.Exit, current)
	case current == "":
		if len(s.samples) > 0 && (old.Exit != "" || !h.observed || h.blocked != reason) {
			h.record("blocked", reason, old.Exit, "")
		}
	case old.Exit == "" && s.failover.previous != "" && s.failover.previous != current:
		h.record("switch", s.failover.suspect, s.failover.previous, current)
	case old.Exit == "":
		why := "initial"
		if h.observed {
			why = "restored"
		}
		h.record("opened", why, "", current)
	case old.Exit != current || old.IP != s.selected.IP || old.Country != s.selected.Country:
		h.record("switch", reason, old.Exit, current)
	}
	if current != "" && err == nil {
		if old.Exit != current {
			s.failover.since = time.Now().UTC()
			s.failover.recovered = nil
		}
		s.failover.previous = ""
		s.failover.suspect = ""
	}
	h.granted = err == nil && s.lease != nil && current != ""
	if current == "" {
		h.blocked = reason
	}
	if len(s.samples) > 0 {
		h.observed = true
	}
}

func (loop *supervisorState) discardGrants(reason string) {
	loop.geo.discard(reason)
	for _, g := range loop.extra {
		g.geo.discard(reason)
	}
}
func (s *geoState) discard(reason string) {
	if s == nil {
		return
	}
	if s.history.granted {
		s.history.record("revoke", reason, s.selected.Exit, "")
		s.history.granted = false
	}
	s.stopGuard(false)
}
