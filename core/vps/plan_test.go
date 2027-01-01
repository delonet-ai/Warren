package vps

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"warren/core/routing"
)

const example = "../../docs/warren-next/examples/vps/"

func fixture(t *testing.T) (Inventory, routing.Model) {
	t.Helper()
	b, err := os.ReadFile(example + "inventory.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	m, err := routing.ReadModel(example + "routing.json")
	if err != nil {
		t.Fatal(err)
	}
	return v, m
}
func mustBuild(t *testing.T, inv Inventory, m routing.Model) Plan {
	t.Helper()
	p, err := Build(inv, m)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func TestPlanRolesAndOrder(t *testing.T) {
	v, m := fixture(t)
	p := mustBuild(t, v, m)
	if p.ReadyToApply || p.Mode != "offline" || len(p.Dependencies) != 2 || !slices.Equal(p.Unmanaged, []string{"exit-ai"}) || len(p.Steps) != 4 {
		t.Fatal(p)
	}
	for i, action := range []string{"hop_receiver", "hop_sender", "reverse_receiver", "reverse_initiator"} {
		s := p.Steps[i]
		if s.Action != action || s.Node != []string{"node-west", "node-north", "node-north", "node-west"}[i] || s.Effect != "create" {
			t.Fatal(s)
		}
	}
	for _, d := range p.Dependencies {
		if d.Target != "node-west" || d.Entry != "node-north" || d.Group != "general" {
			t.Fatal(d)
		}
	}
	slices.Reverse(v.Nodes)
	slices.Reverse(v.Paths)
	slices.Reverse(v.Bindings)
	slices.Reverse(m.Endpoints)
	before, _ := json.Marshal([]any{v, m})
	if q := mustBuild(t, v, m); !reflect.DeepEqual(q, p) {
		t.Fatal("non-canonical plan")
	}
	after, _ := json.Marshal([]any{v, m})
	if string(before) != string(after) {
		t.Fatal("mutated inputs")
	}
	for _, x := range []string{"SHA256:", "lab-general-b", "192.0.2.10", "198.51.100.20"} {
		raw, _ := json.Marshal(p)
		if strings.Contains(string(raw), x) {
			t.Fatal("private input in plan")
		}
	}
}
func TestLegacyAndDirect(t *testing.T) {
	v, m := fixture(t)
	legacy, err := routing.ReadModel(example + "../routing-policy.json")
	if err != nil {
		t.Fatal(err)
	}
	old := Inventory{Unmanaged: []string{"exit-main", "exit-ai"}, Schema: 1, Revision: 1, Nodes: []Node{}, Exits: []Exit{}, Paths: []Path{}, Bindings: []Binding{}, Reserves: []Reserve{}, Resources: []Resource{}}
	if len(mustBuild(t, old, legacy).Steps) != 0 {
		t.Fatal("import requires provisioning")
	}
	transit := m.Endpoints[0]
	transit.ID = "transit"
	transit.TransitOnly = true
	transit.CredentialRef = "transit-key"
	legacy.Endpoints[0].Server = "203.0.113.90"
	legacy.Endpoints[0].Via = transit.ID
	legacy.Endpoints = append(legacy.Endpoints, transit)
	old.Unmanaged = append(old.Unmanaged, "transit")
	hash := routing.ModelHash(legacy)
	plan := mustBuild(t, old, legacy)
	if routing.ModelHash(legacy) != hash || len(plan.Steps) != 0 || len(plan.Unmanaged) != 3 {
		t.Fatal("via changed")
	}
	v.Reserves = []Reserve{}
	v.Paths[0].Entry = ""
	v.Paths[0].Kind = "direct"
	m.Endpoints[0].Server = v.Nodes[1].Address
	p := mustBuild(t, v, m)
	if len(p.Steps) != 3 || p.Steps[0].Action != "direct_inbound" || p.Steps[0].Node != "node-west" {
		t.Fatal(p.Steps)
	}
	m.Endpoints = append(m.Endpoints, transit)
	m.Endpoints[0].Via = transit.ID
	v.Unmanaged = append(v.Unmanaged, "transit")
	if _, err := Build(v, m); err == nil {
		t.Fatal("managed via accepted")
	}
}
func TestRejectInvalidSnapshot(t *testing.T) {
	cases := map[string]func(*Inventory, *routing.Model){
		"missing binding": func(v *Inventory, m *routing.Model) { v.Bindings = v.Bindings[:1]; v.Reserves = []Reserve{} },
		"mixed ownership": func(v *Inventory, m *routing.Model) { v.Unmanaged = append(v.Unmanaged, v.Bindings[0].Endpoint) },
		"missing":         func(v *Inventory, m *routing.Model) { v.Resources = nil },
		"unknown schema":  func(v *Inventory, m *routing.Model) { v.Schema++ },
		"alias":           func(v *Inventory, m *routing.Model) { v.Nodes[1].Address = v.Nodes[0].Address },
		"host key":        func(v *Inventory, m *routing.Model) { v.Nodes[0].ObservedKey = "other" },
		"same key": func(v *Inventory, m *routing.Model) {
			v.Nodes[1].HostKey = v.Nodes[0].HostKey
			v.Nodes[1].ObservedKey = v.Nodes[1].HostKey
		},
		"loop":         func(v *Inventory, m *routing.Model) { v.Paths[0].Entry = "node-west" },
		"no target":    func(v *Inventory, m *routing.Model) { v.Exits[0].Node = "missing" },
		"wrong target": func(v *Inventory, m *routing.Model) { v.Bindings[0].Exit = "other" },
		"wrong entry":  func(v *Inventory, m *routing.Model) { m.Endpoints[1].Server = "192.0.2.77" },
		"unknown kind": func(v *Inventory, m *routing.Model) { v.Paths[0].Kind = "auto" },
		"role":         func(v *Inventory, m *routing.Model) { v.Bindings[1].Role = "priority-exit" },
		"shared endpoint": func(v *Inventory, m *routing.Model) {
			m.Groups[1].Members = append(m.Groups[1].Members, m.Endpoints[1].ID)
		},
		"credential alias": func(v *Inventory, m *routing.Model) { m.Endpoints[0].CredentialRef = m.Endpoints[1].CredentialRef },
		"duplicate":        func(v *Inventory, m *routing.Model) { v.Bindings = append(v.Bindings, v.Bindings[1]) },
		"stale version":    func(v *Inventory, m *routing.Model) { v.Paths[1].Revision++ },
		"unsupported":      func(v *Inventory, m *routing.Model) { v.Nodes[0].Reverse = false },
		"read only":        func(v *Inventory, m *routing.Model) { v.Nodes[1].Managed = false },
		"cold unavailable": func(v *Inventory, m *routing.Model) { v.Reserves[0].Preparation = "on_demand" },
		"second selector": func(v *Inventory, m *routing.Model) {
			m.Groups[0].Mode = "urltest"
			m.Groups[0].ProbeURL = "https://example.test/"
		},
		"different E": func(v *Inventory, m *routing.Model) {
			v.Exits = append(v.Exits, Exit{"other", "node-west"})
			v.Paths[0].Exit = "other"
			v.Bindings[0].Exit = "other"
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			v, m := fixture(t)
			change(&v, &m)
			if _, err := Build(v, m); err == nil {
				t.Fatal("invalid plan accepted")
			}
		})
	}
}
func TestPreparationAndKeep(t *testing.T) {
	v, m := fixture(t)
	v.Nodes[1].OnDemand = true
	hot := mustBuild(t, v, m)
	v.Reserves[0].Preparation = "on_demand"
	p := mustBuild(t, v, m)
	if hot.Digest == p.Digest || p.Steps[3].Action != "prepare_on_demand" || p.Steps[3].Version == hot.Steps[3].Version {
		t.Fatal("on demand indistinguishable from hot")
	}
	for _, s := range p.Steps {
		v.Resources = append(v.Resources, Resource{s.Node, s.Binding, true, s.Version})
	}
	result, err := Simulate(v, m, "", 0)
	if err != nil || result.Writes != 0 || len(result.Events) != 4 {
		t.Fatal(result, err)
	}
	for _, e := range result.Events {
		if e.State != "kept" {
			t.Fatal(e)
		}
	}
	v.Resources[0].Managed = false
	if _, err := Build(v, m); err == nil {
		t.Fatal("foreign owner")
	}
	v.Resources[0].Managed = true
	v.Bindings[0].CredentialRevision++
	if _, err := Build(v, m); err == nil {
		t.Fatal("stale observed resource reused")
	}
}
func TestInterruptionEachBoundary(t *testing.T) {
	v, m := fixture(t)
	for _, fault := range []string{"before-write", "after-write", "foreign-owner"} {
		for i := 1; i <= 4; i++ {
			r, err := Simulate(v, m, fault, i)
			if err != nil {
				t.Fatal(err)
			}
			want, expected, event := "simulated_prepared", 4, "reconciled"
			if fault == "before-write" {
				event = "verified_absent"
			}
			if fault == "foreign-owner" {
				want, expected, event = "needs_reconcile", i, "conflict"
			}
			if r.State != want || r.Writes != expected || !slices.Contains(r.Events, Event{i, event}) {
				t.Fatal(fault, i, r)
			}
		}
	}
}
func TestStaleAndConcurrentRequests(t *testing.T) {
	v, m := fixture(t)
	p := mustBuild(t, v, m)
	s := simulator{&ledger{}, observations{}}
	j, err := s.store.begin("req", p.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.store.begin("req", "other"); err == nil {
		t.Fatal("rebound request")
	}
	for _, mutate := range []func(*Inventory){
		func(i *Inventory) { i.Nodes[0].AdapterRevision++ },
		func(i *Inventory) { i.Revision++ },
		func(i *Inventory) { i.Bindings[0].CredentialRevision++ },
		func(i *Inventory) { i.Nodes[1].ObservedKey = "unknown" },
	} {
		changed, _ := fixture(t)
		mutate(&changed)
		if err = s.run(changed, m, j, 0, "", &Simulation{}); err == nil || len(s.facts) > 0 {
			t.Fatal("changed dependency accepted")
		}
	}
	var wg sync.WaitGroup
	var results [2]Simulation
	for i := range results {
		wg.Go(func() {
			same, err := s.store.begin("req", p.Digest)
			if err != nil || j != same {
				t.Error("duplicate request")
				return
			}
			if err := s.run(v, m, same, 0, "", &results[i]); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if results[0].Writes+results[1].Writes != 4 || len(s.facts) != 4 {
		t.Fatal("duplicate write")
	}
	other, _ := s.store.begin("other", p.Digest)
	var stale Simulation
	if err := s.run(v, m, other, 0, "", &stale); err != nil || stale.State != "needs_reconcile" || stale.Writes != 0 {
		t.Fatal("second stale plan applied")
	}
}

func TestOrderedPathsPerExit(t *testing.T) {
	v, m := fixture(t)
	r := v.Reserves[0]
	v.Reserves = []Reserve{{Group: r.Group, Order: []string{r.Backup, r.Primary}, Preparation: "hot", AutoReturn: true}}
	first := mustBuild(t, v, m)
	v.Paths[0].Entry = ""
	v.Paths[0].Kind = "direct"
	m.Endpoints[0].Server = v.Nodes[1].Address
	before := mustBuild(t, v, m)
	slices.Reverse(v.Reserves[0].Order)
	after := mustBuild(t, v, m)
	if first.Digest == before.Digest || before.Digest == after.Digest || !reflect.DeepEqual(before.Steps, after.Steps) {
		t.Fatal("order lost or needless rotation")
	}
	v.Reserves[0].Order = []string{r.Primary, r.Primary}
	if _, e := Build(v, m); e == nil {
		t.Fatal("duplicate")
	}
	v.Reserves[0].Order = []string{r.Backup}
	v.Reserves[0].AutoReturn = false
	mustBuild(t, v, m)
}
