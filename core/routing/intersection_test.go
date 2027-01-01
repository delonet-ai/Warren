package routing

import (
	"slices"
	"testing"
)

func TestListIntersections(t *testing.T) {
	p := Prepared{snapshots: map[string]Snapshot{}}
	add := func(id, kind string, rows ...string) {
		slices.Sort(rows)
		p.snapshots[id] = Snapshot{ID: id, Kind: kind, Entries: rows, Count: len(rows)}
	}
	add("suffix", "domain-suffix", "company.test", "cdn.example.test")
	add("other", "domain-suffix", "example.test", "app.company.test", "notcompany.test")
	add("exact", "domain-exact", "company.test", "app.company.test", "other.test")
	add("network", "ipv4-cidr", "192.0.2.0/24", "198.51.100.0/28")
	add("sub", "ipv4-cidr", "192.0.2.0/29", "198.51.100.0/24", "192.0.2.128/25")
	add("pattern", "domain-regex", "^company")
	for _, test := range []struct {
		a, b string
		want []string
	}{
		{"suffix", "other", []string{"app.company.test", "cdn.example.test"}},
		{"suffix", "exact", []string{"app.company.test", "company.test"}},
		{"other", "exact", []string{"app.company.test"}},
		{"network", "sub", []string{"192.0.2.0/29", "192.0.2.128/25", "198.51.100.0/28"}},
	} {
		for _, pair := range [][2]string{{test.a, test.b}, {test.b, test.a}} {
			got, e := p.Intersections(pair[0], pair[1])
			if e != nil || !slices.Equal(got, test.want) {
				t.Fatal(pair, got, e)
			}
		}
	}
	for _, id := range []string{"suffix", "network", "pattern", "missing"} {
		if _, err := p.Intersections("suffix", id); err == nil {
			t.Fatal("invalid comparison", id)
		}
	}
}
