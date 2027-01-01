package lab

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"warren/core/routing"
	"warren/core/state"
)

func singleFixture(t *testing.T) (*editor, PanelChange) {
	t.Helper()
	b := Binding{Version: 1, WANInterface: "eth1", WANMAC: "02:00:00:00:00:01", LANIP: "192.168.1.1", LANPrefix: "192.168.1.0/24", Interfaces: []string{"br-lan"}, ProbeGroup: "general"}
	c := PanelChange{Client: b.LANPrefix, DNS: "1.1.1.1", Full: new(false), Single: &singlePoint{Sources: []string{"inside", "meta", "telegram", "cloudflare"}},
		Exits: []PanelExit{{ID: "main", Group: "general", Link: testLink("203.0.113.25")}}, Groups: []PanelGroup{{Group: "general", Mode: "select", Allowed: []string{"203.0.113.26"}}},
		Lists: []PanelList{{"direct", "domain-suffix", "exclusion", "create", "bank.test"}, {"proxy", "domain-suffix", "normal", "create", "video.test"}, {"direct-ip", "ipv4-cidr", "exclusion", "create", "192.0.2.6/32"}, {"blocked", "domain-suffix", "block", "create", "ads.bank.test"}}}
	ed, e := newEditor(b, c)
	if e != nil {
		t.Fatal(e)
	}
	return ed, c
}
func sampleFeed(_ context.Context, url, via string) ([]byte, error) {
	if via != "wan" {
		return nil, errors.New("no route before installation")
	}
	if strings.Contains(url, "Subnets/") {
		return []byte("192.0.2.0/24"), nil
	}
	return []byte("bank.test\n" + strings.TrimSuffix(filepath.Base(url), ".lst") + ".test"), nil
}
func TestSinglePoint(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "review")
	var before []byte
	for _, token := range []string{"", "confirm"} {
		ed, c := singleFixture(t)
		fetch := sampleFeed
		if token != "" {
			fetch = func(context.Context, string, string) ([]byte, error) { return nil, errors.New("must use preview") }
		}
		if err := ed.prepareSingle(&c, dir, "user", token, fetch); err != nil {
			t.Fatal(err)
		}
		s, e := ed.build(c)
		if e != nil {
			t.Fatal(e)
		}
		if len(ed.feeds) != 4 || s.binding.PriorityGroup != "" || !s.binding.wholeLAN() {
			t.Fatal("wrong profile")
		}
		for _, f := range ed.feeds {
			if f.Hours != 168 || f.Via != "general" || f.Updated == 0 {
				t.Fatal("wrong feed settings")
			}
		}
		raw := s.files["mihomo.yaml"]
		if token == "" {
			before = s.policy
		} else if !bytes.Equal(s.policy, before) {
			t.Fatal("preview changed")
		}
		if !bytes.Contains(raw, []byte("RULE-SET,lst-proxy,warren-group-general")) || !bytes.Contains(raw, []byte("MATCH,DIRECT")) {
			t.Fatal("missing gate or direct")
		}
		p := PersistentBackend{binding: s.binding, settings: s.settings}
		if !p.deferMainProbe(state.View{Rejoining: true}) || p.deferMainProbe(state.View{}) || p.deferMainProbe(state.View{RollbackID: "rollback", Rejoining: true}) {
			t.Fatal("wrong recovery scope")
		}
		p.settings = nil
		if p.deferMainProbe(state.View{Rejoining: true}) {
			t.Fatal("ungated route on restart")
		}
		for _, src := range []string{"192.168.1.2", "192.168.1.254"} {
			for _, q := range [][3]string{{"example.org", "198.51.100.5", "direct"}, {"sub.bank.test", "192.0.2.5", "direct"}, {"ads.bank.test", "192.0.2.5", "block"}, {"video.test", "192.0.2.6", "direct"}, {"video.test", "198.51.100.4", "route"}, {"telegram.test", "198.51.100.4", "route"}, {"other.test", "192.0.2.9", "route"}} {
				r, e := s.prepared.Explain(routing.Query{Source: src, Interface: "br-lan", Domain: q[0], Destination: q[1]})
				if e != nil || r.Action != q[2] || r.Action == "route" && r.GroupRef != "general" {
					t.Fatal(q, r, e)
				}
			}
		}
	}
}
func TestSingleRejections(t *testing.T) {
	for _, bad := range []func(*PanelChange){
		func(c *PanelChange) { c.Sequence = 1 }, func(c *PanelChange) { c.Full = new(true) }, func(c *PanelChange) { c.Client = "192.168.1.5" },
		func(c *PanelChange) { c.Single.Sources = []string{"inside", "inside"} }, func(c *PanelChange) { c.Single.Sources = []string{"domain-suffix"} },
		func(c *PanelChange) { c.Groups[0].Allowed = nil }, func(c *PanelChange) { c.Lists[0].ID = "meta-ip" }, func(c *PanelChange) { c.Lists = nil; c.Single.Sources = nil },
	} {
		ed, c := singleFixture(t)
		bad(&c)
		if e := ed.prepareSingle(&c, t.TempDir(), "user", "", sampleFeed); e == nil {
			t.Fatal("unsafe preset")
		}
	}
	ed, c := singleFixture(t)
	if e := ed.prepareSingle(&c, filepath.Join(t.TempDir(), "review"), "user", "", func(ctx context.Context, u, via string) ([]byte, error) {
		if strings.Contains(u, "Subnets/IPv4/telegram") {
			return nil, errors.New("offline")
		}
		return sampleFeed(ctx, u, via)
	}); e == nil {
		t.Fatal("lost part accepted")
	}
	ed, c = singleFixture(t)
	c.Single.Sources = nil
	if e := ed.prepareSingle(&c, t.TempDir(), "user", "", nil); e != nil {
		t.Fatal(e)
	}
	if _, e := ed.build(c); e != nil {
		t.Fatal(e)
	}
}
func TestSinglePrivateCorpus(t *testing.T) {
	dir := os.Getenv("WARREN_SINGLE_CORPUS")
	if dir == "" {
		t.Skip("optional local fixtures")
	}
	ed, c := singleFixture(t)
	c.Lists = c.Lists[:2]
	for i, l := range c.Lists {
		b, e := os.ReadFile(filepath.Join(dir, l.ID+".txt"))
		if e != nil {
			t.Fatal(e)
		}
		c.Lists[i].Text = string(b)
	}
	if err := ed.prepareSingle(&c, filepath.Join(t.TempDir(), "session"), "user", "", func(_ context.Context, url, via string) ([]byte, error) {
		return os.ReadFile(filepath.Join(dir, strings.TrimPrefix(url, itdogBase)))
	}); err != nil {
		t.Fatal(err)
	}
	s, e := ed.build(c)
	if e != nil {
		t.Fatal(e)
	}
	checks := 0
	for _, src := range []string{"192.168.1.2", "192.168.1.254"} {
		for _, l := range s.plan.Model.Lists {
			for _, v := range s.prepared.Entries(l.ID) {
				q := routing.Query{Source: src, Interface: "br-lan", Domain: v, Destination: "192.0.2.1"}
				if l.Kind == "ipv4-cidr" {
					q.Domain = "example.test"
					q.Destination = netip.MustParsePrefix(v).Addr().String()
				}
				if l.ID == "direct" {
					q.Domain = "sub." + v
					q.Destination = "173.245.48.6"
				}
				r, e := s.prepared.Explain(q)
				if e != nil || l.ID == "direct" && r.Action != "direct" || l.ID != "direct" && r.GroupRef != "general" {
					t.Fatal("route mismatch", l.ID, checks)
				}
				checks++
			}
		}
	}
	t.Log("route decisions", checks)
}

func TestInitialFeedRetry(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		recover bool
		want    int
	}{
		{"transient", errFeedTransport, true, 2},
		{"persistent", errFeedTransport, false, 2},
		{"rejected", panelError("invalid response"), false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ed, c := singleFixture(t)
			c.Single.Sources = []string{"telegram"}
			domains, networks := 0, 0
			var first context.Context
			fetch := func(ctx context.Context, u, via string) ([]byte, error) {
				if strings.Contains(u, "Subnets/") {
					networks++
					if networks == 1 {
						first = ctx
						return nil, tc.err
					}
					if first != ctx {
						t.Error("retry reset the deadline")
					}
					if !tc.recover {
						return nil, tc.err
					}
				} else {
					domains++
				}
				return sampleFeed(ctx, u, via)
			}
			err := ed.prepareSingle(&c, filepath.Join(t.TempDir(), "review"), "user", "", fetch)
			if (err == nil) != tc.recover || networks != tc.want || domains != 1 || (err != nil && len(ed.feeds) != 0) {
				t.Fatalf("domains=%d networks=%d feeds=%d err=%v", domains, networks, len(ed.feeds), err)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	_, err := initialFeedFetch(func(context.Context, string, string) ([]byte, error) {
		calls++
		cancel()
		return nil, errFeedTransport
	})(ctx, "", "wan")
	if err == nil || calls != 1 {
		t.Fatal("retried after cancellation")
	}
}
