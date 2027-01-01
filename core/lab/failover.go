package lab

import (
	"context"
	"crypto/tls"
	"net"
	"slices"
	"strconv"
	"time"

	"warren/core/routing"
)

const (
	ratingInterval   = 30 * time.Minute
	diagnosticWindow = 5 * time.Second
	activeInterval   = 5 * time.Second
)

// Owned by the supervisor for one generation. No remembered choice authorizes
// traffic. A candidate always needs a fresh pair from the current decision.
type failoverState struct {
	recovered    map[string]time.Time
	previous     string
	suspect      string
	confirming   bool
	since        time.Time
	until        time.Time
	nextRating   time.Time
	nextRecovery time.Time
	ranking      map[string]int64
	recent       map[string][]int64
	probation    map[string]int
	full         bool
	control      string
}

func (f *failoverState) observe(g groupGate, samples []geoSample, now time.Time) {
	if f.recent == nil {
		f.recent = map[string][]int64{}
		f.probation = map[string]int{}
	}
	for _, v := range samples {
		if v.reason(g, now) != "" {
			f.recent[v.Exit] = nil
			if f.probation[v.Exit] > 0 {
				f.probation[v.Exit] = 2
			}
			continue
		}
		if f.probation[v.Exit] > 0 {
			f.probation[v.Exit]--
		}
		xs := append(f.recent[v.Exit], v.MS)
		if len(xs) > 3 {
			xs = xs[len(xs)-3:]
		}
		f.recent[v.Exit] = xs
	}
	if f.full && !now.Before(f.nextRating) {
		f.ranking = map[string]int64{}
		for id, values := range f.recent {
			if len(values) == 0 {
				continue
			}
			x := slices.Clone(values)
			slices.Sort(x)
			f.ranking[id] = x[len(x)/2]
		}
		f.nextRating = now.Add(ratingInterval)
	}
}

func (f *failoverState) score(v geoSample, now time.Time) int64 {
	if ms, ok := f.ranking[v.Exit]; ok && now.Before(f.nextRating) {
		return ms
	}
	return v.MS
}

func (s *geoState) acceptRound(g groupGate, samples []geoSample, now time.Time) {
	f := &s.failover
	f.observe(g, samples, now)
	s.observeReturns(g, samples, now)
	s.next = now.Add(activeInterval)
	current := s.selected.Exit
	if f.confirming {
		f.confirming = false
		f.until = time.Time{}
		for _, v := range samples {
			if v.Exit == f.previous {
				f.control = v.Control
				if v.reason(g, now) != "" {
					f.probation[v.Exit] = 2
				}
			}
		}
		return
	}
	if current == "" || s.lease != nil {
		return
	}
	reason := s.pathReason(g, s.selected, now)
	if reason == "" {
		return
	}
	f.previous = current
	f.suspect = reason
	f.control = ""
	if reason == "tcp" || reason == "udp" {
		// Close the client gate first, then probe the whole pool, including
		// the original path. The next decision cannot use the first round.
		f.confirming = true
		f.until = now.Add(diagnosticWindow)
	} else {
		f.probation[current] = 2
	}
}

// A separate TLS destination distinguishes loss of the trace service from
// loss of both destinations. It can never supply an IP or grant access.
func controlTLS(ctx context.Context, port int) string {
	dial := tls.Dialer{Config: &tls.Config{ServerName: "dns.google", MinVersion: tls.VersionTLS12}}
	conn, err := dial.DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(routing.ControlPort(port))))
	if err != nil {
		return "failed"
	}
	conn.Close()
	return "ok"
}

// Immediate resets can exhaust both attempts before a brief outage ends.
// Require a later observation in the same bounded window. Never replace a
// valid response, a conflicting IP or a disallowed country with another try.
func confirmPath(g groupGate, window time.Duration, probe func(time.Duration) geoSample) geoSample {
	start := time.Now()
	end := start.Add(window)
	// Reserve the second half even if the *other* protocol stalls.
	v := probe(window / 2)
	if why := v.reason(g, time.Now()); why != "tcp" && why != "udp" {
		return v
	}
	time.Sleep(time.Until(start.Add(window / 2)))
	if budget := time.Until(end); budget > 0 {
		retry := probe(budget)
		retry.RetryTCP = retry.RetryTCP || v.IP == ""
		retry.RetryUDP = retry.RetryUDP || v.UDP == ""
		v = retry
	}
	if why := v.reason(g, time.Now()); why == "tcp" || why == "udp" {
		time.Sleep(time.Until(end))
	}
	return v
}

func (s *geoState) launchRound(g groupGate, now time.Time) {
	f := &s.failover
	active := s.selected.Exit
	managed := g.geo.Strategy != ""
	f.full = !managed || active == "" || f.confirming || !now.Before(f.nextRating) || s.lease != nil
	// Confirm recovery of a failed path twice before offering it as a spare.
	for _, n := range f.probation {
		if n == 1 || n > 0 && !now.Before(f.nextRecovery) {
			f.full = true
		}
	}
	if pp := g.geo.PathPolicy; pp != nil && pp.AutoReturn && !now.Before(f.nextRecovery) {
		f.full = true
	}
	if f.full {
		f.nextRecovery = now.Add(30 * time.Second)
	}
	candidates := g.geo.Candidates
	if !f.full {
		candidates = []string{active}
	}
	suspect := ""
	if f.confirming {
		suspect = f.previous
	}
	ch := make(chan []geoSample, 1)
	s.scan = ch
	go func() {
		if suspect == "" {
			ch <- g.probePool(candidates, 6*time.Second)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), diagnosticWindow)
		defer cancel()
		control := make(chan string, 1)
		go func() { control <- controlTLS(ctx, g.ports[suspect]) }()
		results := g.scanCandidates(candidates, func(id string) geoSample {
			if id != suspect {
				return probeGeoExit(id, g.ports[id], diagnosticWindow)
			}
			v := confirmPath(g, diagnosticWindow, func(limit time.Duration) geoSample { return probeGeoExit(id, g.ports[id], limit) })
			if v.reason(g, time.Now()) != "" {
				v.Control = <-control
			}
			return v
		})
		ch <- results
	}()
}
