package remote

import "testing"

func TestPathOrderBindsPlan(t *testing.T) {
	p := hotFixture(t)
	paths, err := ParsePaths("reverse,direct,hop", "west", true)
	if err != nil {
		t.Fatal(err)
	}
	p.Paths = paths
	p.Assignment = p.assignment()
	p.Paths.Order[0], p.Paths.Order[1] = p.Paths.Order[1], p.Paths.Order[0]
	if p.matchesAssignment() {
		t.Fatal("order unbound")
	}
	p.Assignment = p.assignment()
	p.Paths.AutoReturn = false
	if p.matchesAssignment() {
		t.Fatal("return unbound")
	}
	for _, in := range [][2]string{{"direct,reverse", ""}, {"reverse,reverse", ""}, {"reverse", "west"}, {"reverse,wan", ""}, {"direct,reverse", "../key"}, {"direct", "west"}, {"reverse,", ""}} {
		if _, err := ParsePaths(in[0], in[1], false); err == nil {
			t.Fatal(in)
		}
	}
	if _, err := ParsePaths("reverse", "", false); err != nil {
		t.Fatal(err)
	}
}
