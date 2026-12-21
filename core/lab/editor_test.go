package lab

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"warren/core/routing"
)

func testLink(ip string) string {
	return "vless://deadc0de-1234-4234-8234-123456789abc@" + ip + ":443?type=tcp&security=reality&fp=chrome&pbk=" + strings.Repeat("A", 43) + "&sid=0123456789abcdef&sni=origin.example.test&flow=xtls-rprx-vision#fixture"
}
func wizardFixture(t *testing.T) *Split {
	t.Helper()
	b := Binding{Version: 1, WANInterface: "eth0", WANMAC: "02:00:00:00:00:01", LANIP: "192.0.2.1", LANPrefix: "192.0.2.0/24", Interfaces: []string{"br-lan"}, ProbeGroup: "general"}
	c := PanelChange{Client: "192.0.2.42", DNS: "192.0.2.53",
		Exits:  []PanelExit{{ID: "main", Group: "general", Link: testLink("203.0.113.25")}, {ID: "ai-one", Group: "ai", Link: testLink("203.0.113.26")}},
		Groups: []PanelGroup{{Group: "general", Mode: "select", Allowed: []string{"203.0.113.25"}}, {Group: "ai", Mode: "select", Allowed: []string{"203.0.113.26"}}},
		Lists:  []PanelList{{"proxy", "domain-suffix", "normal", "create", "example.net"}, {"ai-domains", "domain-suffix", "priority", "create", "example.org"}}}
	ed, e := newEditor(b, c)
	if e != nil {
		t.Fatal(e)
	}
	out, e := ed.build(c)
	if e != nil {
		t.Fatal(e)
	}
	return out
}

func TestPanelEditing(t *testing.T) {
	original := wizardFixture(t)
	for _, name := range []string{"split", "home", "fresh"} {
		t.Run(name, func(t *testing.T) {
			s := original
			if name != "fresh" {
				var e error
				s, e = LoadSplit(splitFixture(t, "../../docs/warren-next/examples/"+name))
				if e != nil {
					t.Fatal(e)
				}
			}
			raw := s.files["mihomo.yaml"]
			creds, e := routing.ReopenSplit(s.prepared, raw, s.binding.LANIP, s.binding.PriorityGroup)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = routing.ReopenSplit(s.prepared, append(bytes.Clone(raw), ' '), s.binding.LANIP, s.binding.PriorityGroup); e == nil {
				t.Fatal("tampered config")
			}
			entries := map[string][]string{}
			for _, l := range s.plan.Model.Lists {
				entries[l.ID] = s.prepared.Entries(l.ID)
			}
			ed := editor{s.plan.Model, s.binding, creds, entries}
			change := PanelChange{Sequence: 1, Lists: []PanelList{{ID: "proxy", Operation: "add", Text: "added.example.org"}},
				Exits:  []PanelExit{{ID: "extra", Group: "general", Link: testLink("203.0.113.29")}},
				Groups: []PanelGroup{{Group: "general", Mode: "select", Member: "extra", Allowed: []string{"203.0.113.29"}}}}
			next, e := ed.build(change)
			if e != nil {
				t.Fatal(e)
			}
			if !bytes.Contains(next.files["mihomo.yaml"], []byte("203.0.113.29")) || len(next.prepared.Entries("proxy")) != len(s.prepared.Entries("proxy"))+1 {
				t.Fatal("lost edits")
			}
			if _, e = ed.build(PanelChange{Sequence: 1, Lists: []PanelList{{ID: "../escape", Operation: "create"}}}); e == nil {
				t.Fatal("unsafe name")
			}
		})
	}
}
func TestPanelApproval(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "reviews")
	payload := []byte(testLink("203.0.113.25"))
	key, e := review(dir, "session", "", payload, time.Now())
	if e != nil {
		t.Fatal(e)
	}
	files, _ := os.ReadDir(dir)
	raw, _ := os.ReadFile(filepath.Join(dir, files[0].Name()))
	if len(raw) != 64 || bytes.Contains(raw, payload) {
		t.Fatal("secret in review")
	}
	if _, e = review(dir, "other", key, payload, time.Now()); e == nil {
		t.Fatal("session")
	}
	if _, e = review(dir, "session", key, []byte("changed"), time.Now()); e == nil {
		t.Fatal("payload")
	}
	if _, e = review(dir, "session", key, payload, time.Now().Add(6*time.Minute)); e == nil {
		t.Fatal("expired")
	}
	if _, e = review(dir, "session", key, payload, time.Now()); e != nil {
		t.Fatal(e)
	}
	if _, e = review(dir, "session", key, payload, time.Now()); e == nil {
		t.Fatal("replay")
	}
	for _, bad := range []string{"", testLink("10.0.0.1"), strings.Replace(testLink("127.0.0.1"), "type=tcp", "type=ws", 1)} {
		if _, _, e := parseLink(strings.TrimSuffix(bad, "#fixture") + "&unsupported=1"); e == nil {
			t.Fatal("unsupported link")
		}
	}
}

func TestPanelListLifecycle(t *testing.T) {
	s := wizardFixture(t)
	ed := &editor{model: s.plan.Model, binding: s.binding, contents: map[string][]string{}}
	for _, l := range s.plan.Model.Lists {
		ed.contents[l.ID] = s.prepared.Entries(l.ID)
	}
	for _, x := range []PanelList{
		{"extras", "domain-exact", "exclusion", "create", "example.net"},
		{ID: "extras", Operation: "replace", Text: "one.example.net\ntwo.example.net"},
		{ID: "extras", Operation: "remove", Text: "one.example.net"},
	} {
		if e := ed.lists([]PanelList{x}); e != nil {
			t.Fatal(e)
		}
	}
	page, e := panelPage(ed.contents["extras"], 0)
	if e != nil || page["total"] != 1 || page["entries"].([]string)[0] != "two.example.net" {
		t.Fatal("page")
	}
	if e = ed.lists([]PanelList{{ID: "extras", Operation: "delete"}}); e != nil || len(ed.model.Rules) != 2 || len(ed.model.Lists) != 2 {
		t.Fatal("delete")
	}
	if e = ed.exits(PanelChange{Groups: []PanelGroup{{Group: "general", Mode: "urltest"}}}); e != nil {
		t.Fatal(e)
	}
	if e = routing.Validate(ed.model); e != nil {
		t.Fatal(e)
	}
	if e = ed.exits(PanelChange{Exits: []PanelExit{{ID: "main", Remove: true}}}); e == nil && routing.Validate(ed.model) == nil {
		t.Fatal("removed only main exit")
	}
	if panelTicket("../../etc/config") != "" || PanelWorker(nil) == nil {
		t.Fatal("invalid job")
	}
}

func TestPanelFullWithoutLists(t *testing.T) {
	b := Binding{Version: 1, WANInterface: "eth0", WANMAC: "02:00:00:00:00:01", LANIP: "192.0.2.1", LANPrefix: "192.0.2.0/24", Interfaces: []string{"br-lan"}, ProbeGroup: "general"}
	full := true
	c := PanelChange{Client: "192.0.2.42", DNS: "1.1.1.1", Full: &full, Exits: []PanelExit{{ID: "main", Group: "general", Link: testLink("203.0.113.25")}}, Groups: []PanelGroup{{Group: "general", Allowed: []string{"203.0.113.25"}}}}
	ed, e := newEditor(b, c)
	if e != nil {
		t.Fatal(e)
	}
	s, e := ed.build(c)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = routing.ReadPreviousPlan(s.files["plan.json"]); e != nil {
		t.Fatal(e)
	}
}

func TestPanelResolverAndURLTest(t *testing.T) {
	makeEditor := func() *editor {
		s := wizardFixture(t)
		creds, err := routing.ReopenSplit(s.prepared, s.files["mihomo.yaml"], s.binding.LANIP, s.binding.PriorityGroup)
		if err != nil {
			t.Fatal(err)
		}
		contents := map[string][]string{}
		for _, l := range s.plan.Model.Lists {
			contents[l.ID] = s.prepared.Entries(l.ID)
		}
		return &editor{s.plan.Model, s.binding, creds, contents}
	}
	interval, timeout := 180, 3000
	c := PanelChange{Sequence: 1, DNS: "192.0.2.53", Upstream: "https://9.9.9.9/dns-query",
		Groups: []PanelGroup{{Group: "general", Mode: "urltest", Interval: &interval, Timeout: &timeout}}}
	ed := makeEditor()
	s, err := ed.build(c)
	if err != nil {
		t.Fatal(err)
	}
	dns := s.plan.Model.Settings.DNS
	if dns.Bootstrap[0] != c.DNS || dns.Nameservers[0] != c.Upstream || !bytes.Contains(s.files["mihomo.yaml"], []byte(c.Upstream)) {
		t.Fatal("resolver mismatch")
	}
	if *ed.group("general").Interval != interval || *ed.group("general").Timeout != timeout {
		t.Fatal("probe mismatch")
	}
	for _, bad := range []PanelChange{
		{Sequence: 1, Upstream: c.Upstream},
		{Sequence: 1, DNS: c.DNS, Upstream: "https://host.example.org/dns-query"},
		{Sequence: 1, DNS: c.DNS, Upstream: "https://9.9.9.9/dns-query#skip-cert-verify"},
		{Sequence: 1, DNS: c.Upstream},
		{Sequence: 1, DNS: c.DNS, Client: "192.0.2.78"},
		{Sequence: 1, Groups: []PanelGroup{{Group: "general", Mode: "select", Interval: &interval}}},
	} {
		if _, err := makeEditor().build(bad); err == nil {
			t.Fatal("accepted invalid change")
		}
	}
	interval = 29
	if _, err := makeEditor().build(c); err == nil {
		t.Fatal("short interval")
	}
	interval, timeout = 180, 10001
	if _, err := makeEditor().build(c); err == nil {
		t.Fatal("long timeout")
	}
}
