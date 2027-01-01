package routing

import (
	"net/netip"
	"slices"
)

type Effect struct {
	Entry  string     `json:"entry"`
	Kind   string     `json:"kind"`
	Before Inspection `json:"before"`
	After  Inspection `json:"after"`
}

// Compare the same destination in both generations. Use the base address
// for a prefix, never infer that a single check covers the entire network.
// Only the write-authorized review RPC may return these private examples.
func (p Prepared) CompareLists(next Prepared, client Query) []Effect {
	const limit = 10
	var out []Effect
	seen := map[string]bool{}
	sample := func(s Snapshot, v string) {
		if seen[v] || len(out) >= limit || s.Kind == "domain-regex" {
			return
		}
		q := client
		if s.Kind == "ipv4-cidr" {
			prefix, err := netip.ParsePrefix(v)
			if err != nil {
				return
			}
			q.Destination = prefix.Addr().String()
		} else {
			q.Domain = v
		}
		a, err := p.Inspect(q)
		if err != nil {
			return
		}
		b, err := next.Inspect(q)
		if err != nil {
			return
		}
		for _, trace := range []*Inspection{&a, &b} {
			trace.Matches = trace.Matches[:min(len(trace.Matches), 8)]
			uncertain := trace.Decision.UncertainRules
			trace.Decision.UncertainRules = uncertain[:min(len(uncertain), 8)]
		}
		out = append(out, Effect{v, s.Kind, a, b})
		seen[v] = true
	}
	// Include removals as well as additions, even for a large refresh.
	for _, pair := range [][2]Prepared{{p, next}, {next, p}} {
		for _, l := range pair[0].model.Lists {
			s, t := pair[0].snapshots[l.ID], pair[1].snapshots[l.ID]
			if s.SHA256 == t.SHA256 || s.Kind == "domain-regex" {
				continue
			}
			start := len(out)
			for _, v := range s.Entries {
				if len(out) >= limit || len(out)-start >= 3 {
					break
				}
				if !t.contains(v) {
					sample(s, v)
				}
			}
		}
	}
	old := map[string]Rule{}
	for _, r := range p.model.Rules {
		old[r.ID] = r
	}
	for _, r := range next.model.Rules {
		prev := old[r.ID]
		if prev.Order != nil && *prev.Order == *r.Order && prev.GroupRef == r.GroupRef && prev.Phase == r.Phase {
			continue
		}
		s := next.snapshots[r.ListRef]
		for _, v := range s.Entries[:min(len(s.Entries), 2)] {
			sample(s, v)
		}
	}
	// A parent suffix or wide CIDR can also cover more specific rules.
	// Bound the extra work and surface additional overlaps when space remains.
	if len(out) > 0 && len(out) < limit {
		remaining := 24
		for _, r := range next.model.Rules {
			if len(out) >= limit || remaining == 0 {
				break
			}
			s := next.snapshots[r.ListRef]
			if len(s.Entries) == 0 || seen[s.Entries[0]] {
				continue
			}
			remaining--
			n := len(out)
			sample(s, s.Entries[0])
			if len(out) > n && slices.Equal(out[n].Before.Matches, out[n].After.Matches) {
				out = out[:n]
			}
		}
	}
	return out
}
