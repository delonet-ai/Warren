package remote

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"warren/core/state"
)

func TestRotationGuards(t *testing.T) {
	old := hopFixture(t)
	old.Persistent = true
	old.Phase = "active"
	old.Base = randomID()
	old.Generation = randomID()
	r := state.Record{Active: old.Generation, Desired: old.Generation, Previous: old.Base}
	if !old.mayRotate(r, old.Port+5, "new.warren.test") {
		t.Fatal("valid rotation refused")
	}
	for _, s := range []string{"", "x", "127.0.0.1", "-foo.example", "*.example.com", "host:443", "ok.example\n", "foo.bar/baz", "abc..test", strings.Repeat("x", 64) + ".test"} {
		if old.mayRotate(r, old.Port+6, s) {
			t.Fatal("unsafe SNI", s)
		}
	}
	if old.mayRotate(r, old.Port+4, hopSNI) {
		t.Fatal("overlapping slots")
	}
	r.Previous = randomID()
	if old.mayRotate(r, old.Port+6, hopSNI) {
		t.Fatal("stale snapshot")
	}
	p := hopFixture(t)
	p.Persistent = true
	p.SNI = "rotated.warren.test"
	p.Root = old.ID
	p.Parent = old.ID
	p.Original = old.Base
	p.Port += 5
	p.Assignment = p.assignment()
	if !p.validRotation() || p.endpoint() != old.endpoint() || p.link(0) == old.link(0) || !strings.Contains(p.link(0), p.SNI) {
		t.Fatal("identity")
	}
	for _, entry := range []bool{true, false} {
		b := p.config(entry, p.EntryIP, p.ExitIP)
		if !bytes.Contains(b, []byte(p.SNI)) || bytes.Contains(b, []byte(hopSNI)) {
			t.Fatal("stale origin")
		}
	}
	p.SNI = "other.warren.test"
	if p.matchesAssignment() {
		t.Fatal("unexpected SNI accepted")
	}
}
func TestServiceActionBoundary(t *testing.T) {
	a := Action{Sequence: 2, Pair: "west", Op: "rotate", ID: randomID(), Port: 31000, SNI: "origin.warren.test"}
	if !a.valid() {
		t.Fatal("valid rotation")
	}
	for _, change := range []func(*Action){
		func(x *Action) { x.Pair = "../etc" }, func(x *Action) { x.Op = "exec" }, func(x *Action) { x.ID = "../bad" },
		func(x *Action) { x.Port = 65532 }, func(x *Action) { x.Profile = "bulk" }, func(x *Action) { x.Sequence = 0 },
		func(x *Action) { x.SNI = "a\n.b" }, func(x *Action) { x.Op = "health" },
	} {
		b := a
		change(&b)
		if b.valid() {
			t.Fatal("unexpected operation accepted")
		}
	}
	for _, x := range []Action{{Sequence: 2, Op: "vpn-up"}, {Sequence: 3, Op: "poll"}, {Sequence: 3, Op: "qos", Client: "test", Profile: "priority"}} {
		if !x.valid() {
			t.Fatal(x.Op)
		}
		x.ID = randomID()
		if x.valid() {
			t.Fatal("scope confusion")
		}
	}
}
func TestQoSIsolation(t *testing.T) {
	src := []byte("alpha\t10.0.0.2/32\tlimit_10mbit\nbeta\t10.0.0.3/32\tpriority\n")
	x, err := qosPeers(src)
	if err != nil {
		t.Fatal(err)
	}
	peers := []peer{x["alpha"], x["beta"]}
	b, nft, e := qosChange(peers, Action{Client: "beta", Profile: "off"})
	if e != nil || strings.Count(string(nft), "limit rate over 1250000 bytes/second drop") != 2 || bytes.Contains(nft, []byte("10.0.0.3")) || string(b) != "alpha\t10.0.0.2/32\tlimit_10mbit\n" {
		t.Fatal("other limit lost")
	}
	for _, raw := range []string{"a\t10.0.0.1/24\tbulk", "x;quit\t10.0.0.1/32\tbulk", string(src) + string(src), "x\t10.0.0.1/32\tbad"} {
		if _, e := qosPeers([]byte(raw)); e == nil {
			t.Fatal("invalid profile accepted")
		}
	}
}
func TestServiceReceiptsDoNotLeak(t *testing.T) {
	p := hopFixture(t)
	b, _ := json.Marshal(task{Report: &HopReport{ID: p.ID, State: p.Phase, Port: p.Port}})
	for _, v := range []string{p.Owner, p.Roles[0].Client.Private, p.Roles[0].Client.UUID, p.Source, p.ExitIP} {
		if bytes.Contains(b, []byte(v)) {
			t.Fatal("private value leaked")
		}
	}
}

func TestHandshakeAge(t *testing.T) {
	count, ok := recentPeers("a 10\nb 180\nc 0\nd 360\ne 361", 360)
	if !ok || count != 2 {
		t.Fatal(count)
	}
	if _, ok = recentPeers("incomplete", 360); ok {
		t.Fatal("bad report")
	}
}
