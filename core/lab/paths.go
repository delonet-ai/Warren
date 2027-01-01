package lab

import "time"

// A recovered path must still pass a second full round at least 30s later.
// Only higher-priority paths of the current VPS may preempt a healthy path.
const returnInterval = 30 * time.Second

func (s *geoState) observeReturns(g groupGate, samples []geoSample, now time.Time) {
	f := &s.failover
	pp := g.geo.PathPolicy
	if pp == nil || !pp.AutoReturn || s.selected.Exit == "" || s.lease != nil {
		f.recovered = nil
		return
	}
	if f.recovered == nil {
		f.recovered = map[string]time.Time{}
	}
	for _, v := range samples {
		if v.reason(g, now) != "" || v.IP != s.selected.IP || v.Exit == s.selected.Exit {
			delete(f.recovered, v.Exit)
		} else if _, ok := f.recovered[v.Exit]; !ok {
			f.recovered[v.Exit] = now
		}
	}
}

// Only fresh, authorized candidates are considered. Remember the prior
// egress across a closed gate so the first global VPS cannot steal a retry.
func (s *geoState) choosePath(g groupGate, now time.Time) geoSample {
	f := &s.failover
	pp := g.geo.PathPolicy
	prior := s.selected.Exit
	if prior == "" {
		prior = f.previous
	}
	ip := pp.Address(prior)
	var first, same, current, preferred geoSample
	for _, path := range pp.Paths {
		for _, v := range s.samples {
			if v.Exit != path.Endpoint || v.reason(g, now) != "" || f.probation[v.Exit] > 0 {
				continue
			}
			if first.Exit == "" {
				first = v
			}
			if v.IP != ip {
				continue
			}
			if same.Exit == "" {
				same = v
			}
			if v.Exit == prior {
				current = v
				continue
			}
			if pp.AutoReturn && s.selected.Exit != "" && current.Exit == "" && preferred.Exit == "" {
				if since, ok := f.recovered[v.Exit]; ok && now.Sub(since) >= returnInterval {
					preferred = v
				}
			}
		}
	}
	if current.Exit != "" {
		if preferred.Exit != "" {
			return preferred
		}
		return current
	}
	if same.Exit != "" {
		return same
	}
	return first
}
