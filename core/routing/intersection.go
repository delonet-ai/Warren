package routing

import (
	"net/netip"
	"slices"
)

// Intersections returns concrete names or the narrower network at each
// overlap. Each row is tested against ancestors in the other snapshot,
// avoiding a cartesian product. A shared address never implies a name.
func (p Prepared) Intersections(id, other string) ([]string, error) {
	a, b := p.snapshots[id], p.snapshots[other]
	if a.ID == "" || b.ID == "" || id == other || a.Kind == "domain-regex" || b.Kind == "domain-regex" || (a.Kind == "ipv4-cidr") != (b.Kind == "ipv4-cidr") {
		return nil, invalid("intersection", "выберите два доменных списка или две подборки IPv4")
	}
	out := []string{}
	scan := func(narrow, wide Snapshot) {
		if narrow.Kind == "domain-suffix" && wide.Kind == "domain-exact" {
			return
		}
		for _, v := range narrow.Entries {
			if narrow.Kind == "ipv4-cidr" {
				prefix, err := netip.ParsePrefix(v)
				if err == nil && wide.covers(prefix.Addr(), prefix.Bits()) {
					out = append(out, v)
				}
			} else if wide.matchesDomain(v) {
				out = append(out, v)
			}
		}
	}
	scan(a, b)
	if a.Kind != "domain-exact" || b.Kind != "domain-exact" {
		scan(b, a)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}
