package lab

import (
	"strings"
	"testing"
	"warren/core/routing"
	"warren/core/state"
)

func TestPanelScope(t *testing.T) {
	s, p, _, g := bootFixture(t)
	v, e := p.Panel(s, nil)
	if e != nil || v["plan_error"] != nil || v["schema"] != 1 || v["setup"] != false {
		t.Fatal(e, v["plan_error"])
	}
	raw := string(pretty(v))
	ss, _ := s.Status()
	for _, key := range []string{"origin.example.test", "203.0.113.2", "credential", "deadc0de", "sha256", "controller.sock", "installation", "/etc/", g.ID, ss.Record.Installation} {
		if strings.Contains(raw, key) {
			t.Fatal("unexpected field", key)
		}
	}
	if canStartPanel(ss.Record, Binding{DeviceIdentity: "set"}) || p.StartPanel(s, ss.Record.Sequence) == nil {
		t.Fatal("repeat start")
	}
	plan, prepared, _, e := s.PanelPlan(ss.Record, true)
	if e != nil {
		t.Fatal(e)
	}
	if len(plan.Snapshots) == 0 || len(prepared.Entries(plan.Snapshots[0].ID)) != plan.Snapshots[0].Count {
		t.Fatal("providers")
	}
	if _, e := routing.FromProviders(plan, func(string) ([]byte, error) { return []byte("bad\n"), nil }); e == nil {
		t.Fatal("invalid provider accepted")
	}
}
func TestPanelFirstStart(t *testing.T) {
	s, in, p, _ := persistentFixture(t)
	if _, e := s.Stage(in); e != nil {
		t.Fatal(e)
	}
	ss, _ := s.Status()
	if !canStartPanel(ss.Record, Binding{DeviceIdentity: "set"}) {
		t.Fatal("first start unavailable")
	}
	c := state.NewCoordinator(s, admittedFake{p})
	if c.ApplyInitial(ss.Record.Sequence+1) == nil {
		t.Fatal("stale start")
	}
	if e := c.ApplyInitial(ss.Record.Sequence); e != nil {
		t.Fatal(e)
	}
	next, _ := s.Status()
	if c.ApplyInitial(next.Record.Sequence) == nil {
		t.Fatal("repeated start")
	}
}
