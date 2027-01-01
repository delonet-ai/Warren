package lab

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"warren/core/routing"
	"warren/core/state"
)

func catalogChange(seq uint64) PanelChange {
	return PanelChange{Sequence: seq, Exits: []PanelExit{
		{ID: "de", Group: "catalog", Link: testLink("203.0.113.30")},
		{ID: "ch", Group: "catalog", Link: testLink("203.0.113.31")},
		{ID: "spare", Group: "catalog", Link: testLink("203.0.113.32")}},
		Lists: []PanelList{{ID: "video-list", Operation: "create", Kind: "domain-suffix", Phase: "normal", Text: "youtube.com"}, {ID: "chat-list", Operation: "create", Kind: "domain-suffix", Phase: "normal", Text: "t.me"}},
		Routing: &routing.GroupChanges{Groups: []routing.GroupChange{
			{Op: "create", ID: "video", Name: new("Видео"), Mode: "select", Members: []string{"de"}, Allowed: []string{"203.0.113.30"}},
			{Op: "create", ID: "chat", Name: new("Чат"), Template: "general", Members: []string{"ch"}, Allowed: []string{"203.0.113.31"}}},
			Assignments: []routing.Assignment{{ListRef: "video-list", GroupRef: "video"}, {ListRef: "chat-list", GroupRef: "chat"}}}}
}

func TestCatalogCompilation(t *testing.T) {
	ed := feedEditor(t)
	s, e := ed.build(catalogChange(4))
	if e != nil {
		t.Fatal(e)
	}
	raw := s.files["mihomo.yaml"]
	for _, v := range []string{"RULE-SET,lst-video-list,warren-group-video", "RULE-SET,lst-chat-list,warren-group-chat", "RULE-SET,lst-ai-domains,warren-priority", "RULE-SET,lst-proxy,grp-general"} {
		if !bytes.Contains(raw, []byte(v)) {
			t.Fatal("wrong route", v)
		}
	}
	p := PersistentBackend{binding: s.binding, settings: s.settings}
	gates := p.gates()
	if len(gates) != 3 || gates[1].id != "chat" || gates[1].port != 1539 || gates[2].port != 1540 || gates[2].ips[0] != "203.0.113.30" {
		t.Fatal("non-deterministic checks")
	}
	if _, e = routing.ReopenSplit(s.prepared, raw, s.binding.LANIP, "aitools"); e == nil {
		t.Fatal("opened as v1")
	}
	if _, e = routing.ReopenSplit(s.prepared, raw, s.binding.LANIP, "aitools", "chat", "video"); e != nil {
		t.Fatal(e)
	}
	entries := routing.Catalog(s.plan.Model)
	if !slices.ContainsFunc(entries, func(v routing.CatalogEntry) bool { return v.ID == "spare" && v.Group == "" }) {
		t.Fatal("lost unused exit")
	}
	for _, secret := range []string{"203.0.113.", "deadc0de", "vless://", "origin.example.test"} {
		if strings.Contains(string(pretty(s.Summary())), secret) {
			t.Fatal("private data in catalog")
		}
	}
	if _, e = ed.build(PanelChange{Sequence: 5, Exits: []PanelExit{{ID: "de", Remove: true}}}); e == nil {
		t.Fatal("removed assigned exit")
	}
	if _, e = ed.build(PanelChange{Sequence: 5, Exits: []PanelExit{{ID: "de", Remove: true}}, Routing: &routing.GroupChanges{Groups: []routing.GroupChange{{Op: "update", ID: "video", Members: []string{"spare"}, Allowed: []string{"203.0.113.32"}}}}}); e != nil {
		t.Fatal(e)
	}
}

func testCatalogHistory(t *testing.T, ctx context.Context, st *state.Store, b *PersistentBackend, engine string) {
	read := func() (*editor, state.Record) {
		t.Helper()
		snap, e := st.Status()
		if e != nil {
			t.Fatal(e)
		}
		ed, e := openEditor(st, b, snap.Record)
		if e != nil {
			t.Fatal(e)
		}
		return ed, snap.Record
	}
	ed, r := read()
	coord := state.NewCoordinator(st, &feedPlatform{})
	if e := coord.Apply(r.Revision); e != nil {
		t.Fatal(e)
	}
	ed, r = read()
	legacy := r.Active
	next, e := ed.build(geoChange(r.Sequence))
	if e != nil {
		t.Fatal(e)
	}
	g, e := next.stage(st, engine, r.Revision)
	if e != nil {
		t.Fatal(e)
	}
	if e = coord.Apply(g.Revision); e != nil {
		t.Fatal(e)
	}
	ed, r = read()
	if len(ed.settings) != 4 || ed.group("video") == nil || len(ed.model.Endpoints) != 5 {
		t.Fatal("missing restored catalog")
	}
	base, e := os.MkdirTemp("", "guard-")
	if e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(base)
	home := filepath.Join(base, g.ID)
	v := state.View{Generation: g, EngineHome: filepath.Join(b.root, "generations", g.ID, "engine")}
	if e = b.workspace(v, home); e != nil {
		t.Fatal(e)
	}
	testPriorityController(t, ctx, engine, home, func() {
		mock := *b
		mock.work = base
		binary := filepath.Join(mock.root, "objects", g.EngineSHA256, "mihomo")
		mock.c = &Controller{runner: &persistentRunner{fakeRunner: &fakeRunner{}, engine: &instance{Running: true, PID: 12345, Command: []string{binary, "-d", home, "-f", filepath.Join(home, "mihomo.yaml")}}}}
		testGeoGuard(t, &mock, st, r)
	})
	restore := func(id string) {
		t.Helper()
		restored, err := st.StagePrevious(id, r.Revision)
		if err != nil {
			t.Fatal(err)
		}
		if err = coord.Apply(restored.Revision); err != nil {
			t.Fatal(err)
		}
		ed, r = read()
	}
	restore(legacy)
	if ed.settings != nil || ed.group("video") != nil {
		t.Fatal("legacy rollback failed")
	}
	restore(g.ID)
	next, e = ed.build(PanelChange{Sequence: r.Sequence, Lists: []PanelList{{ID: "video-list", Operation: "add", Text: "another.test"}}})
	if e != nil {
		t.Fatal(e)
	}
	updated, e := next.stage(st, engine, r.Revision)
	if e != nil {
		t.Fatal(e)
	}
	if e = coord.Apply(updated.Revision); e != nil {
		t.Fatal(e)
	}
	ed, r = read()
	if len(ed.contents["video-list"]) != 2 || len(ed.settings) != 4 {
		t.Fatal("settings lost on list update")
	}
	restore(r.Previous)
	if len(ed.contents["video-list"]) != 1 || !slices.ContainsFunc(ed.settings, func(v routing.GroupSettings) bool {
		return v.Name == "Видео" && slices.Equal(v.Allowed, []string{"203.0.113.30", "203.0.113.32"}) && v.Geo != nil && v.Geo.Auto && slices.Equal(v.Geo.Candidates, []string{"de", "spare"})
	}) {
		t.Fatal("catalog rollback failed")
	}
	// Validate a v2 provider with the packaged engine, then roll back
	// through the same store used by a real controller.
	next, e = ed.build(PanelChange{Sequence: r.Sequence, Selection: &listSelection{"video-copy", "video-list", "chat", []string{"youtube.com"}}})
	if e != nil {
		t.Fatal(e)
	}
	copyGen, e := next.stage(st, engine, r.Revision)
	if e != nil {
		t.Fatal(e)
	}
	if e = coord.Apply(copyGen.Revision); e != nil {
		t.Fatal(e)
	}
	ed, r = read()
	if ed.model.SchemaVersion != 2 || !ed.baseline.HasEntry("video-copy", "youtube.com") {
		t.Fatal("missing selection after reopen")
	}
	for _, edit := range []PanelList{
		{ID: "video-copy", Operation: "remove", Text: "youtube.com"},
		{ID: "video-copy", Operation: "delete"},
	} {
		draft, record := read()
		released, err := draft.build(PanelChange{Sequence: record.Sequence, Lists: []PanelList{edit}})
		if err != nil {
			t.Fatal(err)
		}
		effects := routeEffects(draft.baseline, released)
		if len(effects) == 0 || effects[0].Entry != "youtube.com" ||
			effects[0].Before.Decision.RuleID != "video-copy" || effects[0].After.Decision.RuleID != "video-list" {
			t.Fatalf("missing route preview on %s: %+v", edit.Operation, effects)
		}
	}
	restore(r.Previous)
	if ed.model.SchemaVersion != 1 || ed.contents["video-copy"] != nil {
		t.Fatal("failed v2 rollback")
	}
	if e = os.WriteFile(filepath.Join(v.EngineHome, "egress.json"), []byte("{}"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = b.forGeneration(g.ID); e == nil {
		t.Fatal("accepted damaged settings")
	}
}

func TestCatalogSubscriptionRefresh(t *testing.T) {
	ed := feedEditor(t)
	a := feedAction{Op: "add", ID: "news", Source: "meta", Phase: "normal", Via: "wan", Hours: 168}
	f, e := ed.feedRequest(a)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = ed.changeFeed("add", f, feedRows{"news": {"old.example.test"}, "news-ip": {"198.51.100.0/24"}}); e != nil {
		t.Fatal(e)
	}
	change := catalogChange(2)
	change.Routing.Assignments = append(change.Routing.Assignments, routing.Assignment{ListRef: "news", GroupRef: "video"}, routing.Assignment{ListRef: "news-ip", GroupRef: "chat"})
	if _, e = ed.build(change); e != nil {
		t.Fatal(e)
	}
	if _, e = ed.changeFeed("refresh", f, feedRows{"news": {"fresh.example.test"}, "news-ip": {"198.51.100.0/24"}}); e != nil {
		t.Fatal(e)
	}
	s, e := ed.build(PanelChange{Sequence: 3, Feed: &feedAction{Op: "refresh", ID: f.ID}})
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct{ domain, ip, want string }{{"fresh.example.test", "203.0.113.50", "video"}, {"other.test", "198.51.100.2", "chat"}} {
		got, err := s.prepared.Explain(routing.Query{Source: "192.0.2.42", Domain: tc.domain, Destination: tc.ip})
		if err != nil || got.GroupRef != tc.want {
			t.Fatal("lost assignment", err, got)
		}
	}
	if len(s.settings) != 4 || !bytes.Contains(s.policy, []byte("news")) {
		t.Fatal("policy not persisted")
	}
}

func TestCatalogWithoutAI(t *testing.T) {
	ed := feedEditor(t)
	ed.binding.PriorityIPv4s = nil
	ed.binding.PriorityGroup = ""
	ed.model.Groups = slices.DeleteFunc(ed.model.Groups, func(g routing.Group) bool { return g.ID == "aitools" })
	ed.model.Endpoints = slices.DeleteFunc(ed.model.Endpoints, func(ep routing.Endpoint) bool { return ep.ID == "ai-one" })
	if err := ed.lists([]PanelList{{ID: "ai-domains", Operation: "delete"}}); err != nil {
		t.Fatal(err)
	}
	s, e := ed.build(catalogChange(1))
	if e != nil {
		t.Fatal(e)
	}
	if bytes.Contains(s.files["mihomo.yaml"], []byte("warren-priority")) || !bytes.Contains(s.files["mihomo.yaml"], []byte("RULE-SET,lst-chat-list,warren-group-chat")) {
		t.Fatal("implicit priority role")
	}
}
