package routing

import (
	"reflect"
	"testing"
)

func TestGroupTemplateAndOrder(t *testing.T) {
	p, _, _ := fixture(t)
	allowed := map[string][]string{"general": {"203.0.113.1"}, "priority-exit": {"203.0.113.2"}}
	channels := map[string]string{"exit-main": "main", "exit-ai": "ai", "extra": "other"}
	ep := p.model.Endpoints[0]
	ep.ID, ep.Server = "extra", "203.0.113.30"
	p.model.Endpoints = append(p.model.Endpoints, ep)
	base, e := NewGroupDraft(p, "general", "priority-exit", allowed, channels)
	if e != nil {
		t.Fatal(e)
	}
	allowed["general"][0] = "203.0.113.99"
	delete(channels, "extra")
	op := GroupChange{Op: "create", ID: "other", Name: new("Новости"), Members: []string{"extra"}, Template: "general", Allowed: []string{"203.0.113.3"}}
	draft, e := base.Edit(GroupChanges{Groups: []GroupChange{op}})
	if e != nil {
		t.Fatal(e)
	}
	op.Allowed[0] = "203.0.113.99"
	g := draft.p.model.Groups[1]
	if g.ID != "other" || g.Mode != "urltest" || g.ProbeURL != "https://probe.example.test/health" || g.Owner != "user" || len(draft.Groups()[1].Rules) != 0 || g.Members[0] != "extra" || draft.allowed["other"][0] != "203.0.113.3" || draft.allowed["general"][0] != "203.0.113.1" {
		t.Fatal("copied more than selection settings or shared input storage")
	}
	edit := GroupChanges{Assignments: []Assignment{{ListRef: "ai-domains", GroupRef: "other"}}}
	next, e := draft.Edit(edit)
	if e != nil {
		t.Fatal(e)
	}
	for i, r := range draft.p.model.Rules {
		if r.ListRef == "ai-domains" {
			r.GroupRef = "other"
		}
		if !reflect.DeepEqual(next.p.model.Rules[i], r) {
			t.Fatal("priority reassignment changed order or other fields")
		}
	}
	op.Allowed = nil
	if _, e = base.Edit(GroupChanges{Groups: []GroupChange{op}}); e == nil {
		t.Fatal("inherited permissions from template")
	}
}

func TestReassignListsGuards(t *testing.T) {
	p, _, _ := fixture(t)
	for name, alter := range map[string]func(*Model){
		"ambiguous": func(m *Model) {
			for _, r := range m.Rules {
				if r.ListRef == "general-domains" {
					r.ID = "another"
					m.Rules = append(m.Rules, r)
					return
				}
			}
		},
		"scoped": func(m *Model) {
			for i, r := range m.Rules {
				if r.ListRef == "general-domains" {
					m.Rules[i].SourceCIDRs = []string{"192.0.2.42/32"}
				}
			}
		},
		"overflow": func(m *Model) {
			for i, r := range m.Rules {
				if r.Phase == "priority" {
					m.Rules[i].Order = new(2147483647)
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := clone(p.model)
			alter(&m)
			original := clone(m)
			if _, e := ReassignLists(m, "general", []Assignment{{"general-domains", "priority-exit"}}); e == nil {
				t.Fatal("unsafe reassignment")
			}
			if !reflect.DeepEqual(m, original) {
				t.Fatal("mutated source")
			}
		})
	}
}

func TestHopEntryAddressValidation(t *testing.T) {
	const exit = "203.0.113.25"
	ids := []string{"one", "two", "three"}
	entries := []string{"203.0.113.10", "203.0.113.11", "203.0.113.12"}
	p := PathPolicy{}
	m := Model{}
	for i, id := range ids {
		p.Paths = append(p.Paths, ExitPath{Endpoint: id, Kind: "hop", IPv4: exit})
		m.Endpoints = append(m.Endpoints, Endpoint{ID: id, Server: entries[i]})
	}
	check := func(n int, want bool) {
		t.Helper()
		pp := PathPolicy{Paths: p.Paths[:n]}
		if err := pp.validate(m, ids[:n], []string{exit}, "priority", false); (err == nil) != want {
			t.Fatalf("paths=%d want success=%v, got %v", n, want, err)
		}
	}
	check(3, true)
	m.Endpoints[2].Server = m.Endpoints[0].Server
	check(3, false)
	m.Endpoints[0].Server = "bridge.example.org"
	check(1, true)
	check(2, false)
	m.Endpoints[0].Server, m.Endpoints[1].Server = m.Endpoints[1].Server, m.Endpoints[0].Server
	check(2, false)
}
