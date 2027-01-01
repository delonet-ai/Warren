package lab

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"warren/core/routing"
)

func groupFixture(t *testing.T, alias bool) *Split {
	t.Helper()
	dir := splitFixture(t, "../../docs/warren-next/examples/home")
	file := filepath.Join(dir, "routing.json")
	m, err := routing.ReadModel(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"de", "ch"} {
		ep := routing.Endpoint{ID: id, Owner: "user", Type: "vless-reality", Server: "203.0.113.31", Port: 443, CredentialRef: "lab-main"}
		if id == "ch" {
			ep.Server = "203.0.113.32"
		}
		if alias && id == "de" {
			ep.Server = "203.0.113.25"
			ep.CredentialRef = "lab-ai"
		}
		m.Endpoints = append(m.Endpoints, ep)
		for i, g := range m.Groups {
			if g.ID == "general" {
				m.Groups[i].Members = append(g.Members, id)
			}
		}
	}
	m.Lists = append(m.Lists, routing.List{ID: "telegram", Owner: "user", PathRef: "telegram.txt", Kind: "domain-suffix"})
	m.Rules = append(m.Rules, routing.Rule{ID: "msg", ListRef: "telegram", Owner: "user", Order: new(50), Action: "route", Phase: "normal", GroupRef: "general"})
	if err = os.WriteFile(filepath.Join(dir, "lists/telegram.txt"), []byte("telegram.org\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, pretty(m), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := LoadSplit(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func videoAndChat() routing.GroupChanges {
	return routing.GroupChanges{
		Groups: []routing.GroupChange{
			{Op: "create", ID: "video", Name: new("Видео"), Mode: "urltest", Members: []string{"de"}, Allowed: []string{"203.0.113.31"}},
			{Op: "update", ID: "general", Members: []string{"exit-main"}},
			{Op: "create", ID: "chat", Name: new("Мессенджеры"), Mode: "select", Members: []string{"ch"}, Allowed: []string{"203.0.113.32"}},
		},
		Assignments: []routing.Assignment{{ListRef: "proxy", GroupRef: "video"}, {ListRef: "telegram", GroupRef: "chat"}},
	}
}

func TestGroupDraftMigration(t *testing.T) {
	for _, name := range []string{"split", "home"} {
		t.Run(name, func(t *testing.T) {
			dir := splitFixture(t, "../../docs/warren-next/examples/"+name)
			s, err := LoadSplit(dir)
			if err != nil {
				t.Fatal(err)
			}
			d, err := s.groupDraft()
			if err != nil {
				t.Fatal(err)
			}
			rename := routing.GroupChanges{Groups: []routing.GroupChange{{Op: "update", ID: s.binding.ProbeGroup, Name: new("Общая")}}}
			next, err := d.Edit(rename)
			if err != nil {
				t.Fatal(err)
			}
			for _, domain := range []string{"blocked.example.test", "bank.example.test", "chatgpt.com", "llm.example.test", "youtube.com", "other.example.test"} {
				q := routing.Query{Source: "192.0.2.42", Domain: domain, Destination: "203.0.113.98"}
				before, e := s.prepared.Explain(q)
				after, f := next.Explain(q)
				if e != nil || f != nil || !reflect.DeepEqual(before, after) {
					t.Fatal("migration changed decision", domain, e, f)
				}
			}
			if len(d.Groups()) != len(s.plan.Model.Groups) {
				t.Fatal("lost a group")
			}
			for _, g := range next.Groups() {
				if g.AllowedCount != 1 || g.ID == s.binding.ProbeGroup && g.Name != "Общая" {
					t.Fatal("lost name or policy")
				}
			}
		})
	}
}

func TestGroupDraftFourPools(t *testing.T) {
	s := groupFixture(t, false)
	base, err := s.groupDraft()
	if err != nil {
		t.Fatal(err)
	}
	before := pretty(base.Groups())
	changes := videoAndChat()
	draft, err := base.Edit(changes)
	if err != nil {
		t.Fatal(err)
	}
	changes.Groups[0].Members[0] = "exit-ai"
	views := draft.Groups()
	if len(views) != 4 {
		t.Fatal("expected four groups")
	}
	views[0].Members[0] = "corrupt"
	for _, g := range draft.Groups() {
		if g.Members[0] == "corrupt" || g.ID == "video" && (g.Mode != "urltest" || g.Members[0] != "de") {
			t.Fatal("shared slices")
		}
	}
	for domain, want := range map[string]string{"youtube.com": "video", "telegram.org": "chat", "chatgpt.com": "aitools", "bank.example.test": "direct", "blocked.example.test": "block", "other.example.test": "general", "llm.example.test": "aitools"} {
		got, e := draft.Explain(routing.Query{Source: "192.0.2.42", Domain: domain})
		if e != nil || got.State != "matched" || got.GroupRef != want && got.Action != want {
			t.Fatalf("%s: %+v %v", domain, got, e)
		}
	}
	del := routing.GroupChanges{Groups: []routing.GroupChange{{Op: "delete", ID: "video"}}}
	if _, e := draft.Edit(del); e == nil {
		t.Fatal("deleted group still in use")
	}
	del.Assignments = []routing.Assignment{{ListRef: "proxy", GroupRef: "general"}}
	cleared, e := draft.Edit(del)
	if e != nil || len(cleared.Groups()) != 3 || len(draft.Groups()) != 4 {
		t.Fatal("atomic removal", e)
	}
	if !bytes.Equal(before, pretty(base.Groups())) {
		t.Fatal("base modified")
	}
}

func TestGroupDraftRejectsUnsafeChanges(t *testing.T) {
	base, err := groupFixture(t, false).groupDraft()
	if err != nil {
		t.Fatal(err)
	}
	before := pretty(base.Groups())
	for name, edit := range map[string]func(*routing.GroupChanges){
		"duplicate ID":         func(c *routing.GroupChanges) { c.Groups[0].ID = "aitools" },
		"duplicate name":       func(c *routing.GroupChanges) { c.Groups[0].Name = new("AItools") },
		"empty pool":           func(c *routing.GroupChanges) { c.Groups[0].Members = []string{} },
		"missing endpoint":     func(c *routing.GroupChanges) { c.Groups[0].Members = []string{"dummy"} },
		"shared exit":          func(c *routing.GroupChanges) { c.Groups[0].Members = []string{"exit-ai"} },
		"shared IP":            func(c *routing.GroupChanges) { c.Groups[0].Allowed = []string{"203.0.113.26"} },
		"empty policy":         func(c *routing.GroupChanges) { c.Groups[0].Allowed = nil },
		"system IP":            func(c *routing.GroupChanges) { c.Groups[1].Allowed = []string{"203.0.113.101"} },
		"missing group":        func(c *routing.GroupChanges) { c.Assignments[1].GroupRef = "absent" },
		"direct":               func(c *routing.GroupChanges) { c.Assignments[1].ListRef = "direct" },
		"block":                func(c *routing.GroupChanges) { c.Assignments[1].ListRef = "blocked" },
		"duplicate assignment": func(c *routing.GroupChanges) { c.Assignments[1].ListRef = "proxy" },
		"delete role":          func(c *routing.GroupChanges) { c.Groups[1] = routing.GroupChange{Op: "delete", ID: "general"} },
	} {
		t.Run(name, func(t *testing.T) {
			c := videoAndChat()
			edit(&c)
			if _, err := base.Edit(c); err == nil {
				t.Fatal("accepted invalid change")
			}
			if !bytes.Equal(before, pretty(base.Groups())) {
				t.Fatal("partial update")
			}
		})
	}
	alias, e := groupFixture(t, true).groupDraft()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = alias.Edit(videoAndChat()); routing.ExitCode(e) != 3 {
		t.Fatal("missed credential alias", e)
	}
}

func TestGroupPreviewPrivate(t *testing.T) {
	s := groupFixture(t, false)
	original := pretty(s.Summary())
	req := groupRequest{Version: 2, Expected: s.plan.CandidateHash, Changes: videoAndChat(), Queries: []routing.Query{{Source: "192.0.2.42", Domain: "youtube.com"}}}
	file := filepath.Join(t.TempDir(), "draft.json")
	write := func(raw []byte) {
		t.Helper()
		if err := os.WriteFile(file, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(pretty(req))
	out, e := s.PreviewGroups(file)
	if e != nil {
		t.Fatal(e)
	}
	comp := out["decisions"].([]groupComparison)[0]
	if comp.Before.GroupRef != "general" || comp.After.GroupRef != "video" || out["ready_to_apply"] != false {
		t.Fatal("bad preview")
	}
	raw := string(pretty(out))
	for _, private := range []string{"deadc0de", "lab-main", "203.0.113.", "192.0.2.", "youtube.com", "origin.example.test", "generate_204"} {
		if strings.Contains(raw, private) {
			t.Fatal("private data in preview")
		}
	}
	for _, bad := range []string{`{"version":2,"version":2}`, `{"version":2,"changes":{"unknown":true}}`, `{"version":2,"queries":null}`, `{"version":1}`} {
		write([]byte(bad))
		if _, e = s.PreviewGroups(file); routing.ExitCode(e) != 2 {
			t.Fatal("accepted malformed request", e)
		}
	}
	req.Expected = "stale"
	write(pretty(req))
	if _, e = s.PreviewGroups(file); routing.ExitCode(e) != 3 {
		t.Fatal("stale profile", e)
	}
	if !bytes.Equal(original, pretty(s.Summary())) {
		t.Fatal("mutated input")
	}
}
