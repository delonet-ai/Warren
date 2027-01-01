package lab

import (
	"bytes"
	"slices"
	"testing"

	"warren/core/routing"
)

func TestPersonalSelections(t *testing.T) {
	ed := feedEditor(t)
	build := func(c PanelChange) *Split {
		t.Helper()
		c.Sequence = 4
		s, err := ed.build(c)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	f, err := ed.feedRequest(feedAction{Op: "add", ID: "meta", Source: "meta", Phase: "normal", Via: "wan", Hours: 168})
	if err != nil {
		t.Fatal(err)
	}
	rows := feedRows{"meta": {"insta.test", "chat.test", "other.test"}, "meta-ip": {"203.0.113.0/24"}}
	if _, err = ed.changeFeed("add", f, rows); err != nil {
		t.Fatal(err)
	}
	initial := build(catalogChange(4))
	if initial.plan.Model.SchemaVersion != 1 {
		t.Fatal("v1 changed")
	}
	choose := func(id, g string, entries ...string) *Split {
		return build(PanelChange{Selection: &listSelection{id, "meta", g, entries}})
	}
	first := choose("photos", "video", "insta.test")
	effects := routeEffects(initial.prepared, first)
	if len(effects) == 0 || !effects[0].After.Conflict || effects[0].Before.Decision.GroupRef != "general" || effects[0].After.Decision.GroupRef != "video" || !slices.Equal(effects[0].After.Matches, []string{"photos", "meta"}) {
		t.Fatalf("preview: %+v", effects)
	}
	second := choose("messages", "chat", "chat.test", "insta.test")
	check := func(s *Split, domain, want string) {
		t.Helper()
		d, e := s.prepared.Explain(routing.Query{Source: "192.0.2.42", Domain: domain, Destination: "198.51.100.7"})
		if e != nil || d.RuleID != want {
			t.Fatal(domain, d, e)
		}
	}
	check(second, "cdn.insta.test", "photos")
	check(second, "chat.test", "messages")
	check(second, "other.test", "meta")
	if second.plan.Model.SchemaVersion != 2 {
		t.Fatal("missing v2")
	}
	raw := second.files["mihomo.yaml"]
	a := bytes.Index(raw, []byte("RULE-SET,lst-photos,warren-group-video"))
	b := bytes.Index(raw, []byte("RULE-SET,lst-messages,warren-group-chat"))
	if a < 0 || a >= b || b >= bytes.Index(raw, []byte("RULE-SET,lst-ai-domains,warren-priority")) {
		t.Fatal("gate or phase order")
	}
	reversed := build(PanelChange{RuleOrder: []string{"messages", "photos"}})
	check(reversed, "insta.test", "messages")
	restored := build(PanelChange{Lists: []PanelList{{ID: "messages", Operation: "remove", Text: "insta.test"}}})
	check(restored, "insta.test", "photos")
	rows["meta"] = []string{"chat.test", "new.test", "other.test"}
	if _, err = ed.changeFeed("refresh", f, rows); err != nil {
		t.Fatal(err)
	}
	fresh := build(PanelChange{Feed: &feedAction{Op: "refresh", ID: f.ID}})
	check(fresh, "cdn.insta.test", "photos")
	check(fresh, "chat.test", "messages")
	check(fresh, "new.test", "meta")
	check(fresh, "other.test", "meta")
	page, e := selectionPage(fresh.plan.Model, fresh.prepared, "photos", 0, "insta", "")
	if e != nil || !slices.Equal(page["missing"].([]int), []int{0}) {
		t.Fatal(page, e)
	}
	trace, e := fresh.prepared.Inspect(routing.Query{Source: "192.0.2.42", Destination: "203.0.113.9"})
	if e != nil || trace.Decision.State != "unknown" || trace.Conditional == nil || trace.Conditional.RuleID != "meta-ip" {
		t.Fatal(trace, e)
	}
	protected := build(PanelChange{Lists: []PanelList{
		{ID: "skip", Operation: "create", Phase: "exclusion", Kind: "domain-exact", Text: "direct.insta.test\nblocked.insta.test"},
		{ID: "deny", Operation: "create", Phase: "block", Kind: "domain-exact", Text: "blocked.insta.test"},
	}})
	check(protected, "direct.insta.test", "skip")
	check(protected, "blocked.insta.test", "deny")
	moved := build(PanelChange{Routing: &routing.GroupChanges{Assignments: []routing.Assignment{{ListRef: "photos", GroupRef: "general"}, {ListRef: "meta", GroupRef: "video"}, {ListRef: "meta-ip", GroupRef: "video"}}}})
	check(moved, "insta.test", "photos")
	if !bytes.Contains(moved.files["mihomo.yaml"], []byte("RULE-SET,lst-photos,grp-general")) {
		t.Fatal("main route")
	}
	released := build(PanelChange{Lists: []PanelList{{ID: "photos", Operation: "delete"}, {ID: "messages", Operation: "remove", Text: "chat.test"}}})
	check(released, "insta.test", "final")
	check(released, "chat.test", "meta")
	if released.plan.Model.SchemaVersion != 1 {
		t.Fatal("last copy removed")
	}
}

func TestSelectionBoundaries(t *testing.T) {
	ed := feedEditor(t)
	if _, err := ed.build(PanelChange{Sequence: 1, Selection: &listSelection{"copy", "proxy", "general", []string{"example.net"}}}); err != nil {
		t.Fatal(err)
	}
	for _, change := range []PanelChange{
		{Selection: &listSelection{"bad", "proxy", "general", []string{"absent.test"}}},
		{RuleOrder: []string{"copy", "proxy"}}, {RuleOrder: []string{"copy", "copy"}},
		{Lists: []PanelList{{ID: "proxy", Operation: "delete"}}},
		{Lists: []PanelList{{ID: "copy", Operation: "add", Text: "absent.test"}}},
	} {
		change.Sequence = 2
		if _, e := ed.build(change); e == nil {
			t.Fatal("accepted invalid change")
		}
	}
	m := ed.model
	m.SchemaVersion = 1
	if routing.Validate(m) == nil {
		t.Fatal("v1 accepted a v2 field")
	}
}
