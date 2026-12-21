package state

import (
	"path/filepath"
	"warren/core/routing"
)

// PanelPlan reads only metadata and (on request) rule providers. No engine
// secrets, writer lock or binary hashing on each dashboard refresh.
func (s *Store) PanelPlan(r Record, explain bool) (routing.Plan, routing.Prepared, uint64, error) {
	var zero routing.Plan
	var prepared routing.Prepared
	id := r.Active
	if id == "" {
		id = r.Desired
	}
	if !idPattern.MatchString(id) {
		return zero, prepared, 0, fault(3, "нет поколения")
	}
	base := filepath.Join(s.root, "generations", id)
	var m Manifest
	b, e := privateRead(filepath.Join(base, "generation.json"), 1<<20)
	if e != nil || routing.DecodeObject(b, &m) != nil || (m.Version != 1 && m.Version != 2) || m.ID != id || m.Installation != r.Installation || m.Revision == 0 || m.Revision > r.Revision {
		return zero, prepared, 0, fault(3, "ошибка поколения")
	}
	read := func(name string) ([]byte, error) {
		if name != "plan.json" && !providerPattern.MatchString(name) {
			return nil, fault(2, "неизвестный ресурс")
		}
		data, e := privateRead(filepath.Join(base, "engine", name), 8<<20)
		if e != nil || digest(data) != m.Files[name] {
			return nil, fault(2, "поколение изменилось")
		}
		return data, nil
	}
	data, e := read("plan.json")
	if e != nil {
		return zero, prepared, 0, e
	}
	plan, e := routing.ReadPreviousPlan(data)
	if e != nil {
		return zero, prepared, 0, e
	}
	if explain {
		prepared, e = routing.FromProviders(plan, read)
	}
	return plan, prepared, m.Revision, e
}

// ExitPolicy is optional only for the original v1 generations. Its digest
// belongs to the generation so a rollback also restores its IP checks.
func ExitPolicy(root, id, installation string) ([]byte, error) {
	if !idPattern.MatchString(id) {
		return nil, fault(2, "неверный идентификатор поколения")
	}
	home := filepath.Join(root, "generations", id)
	raw, e := privateRead(filepath.Join(home, "generation.json"), 1<<20)
	var m Manifest
	if e != nil || routing.DecodeObject(raw, &m) != nil || m.ID != id || m.Installation != installation {
		return nil, fault(2, "не подтверждена версия политики выходов")
	}
	if m.Version == 1 && m.Files["egress.json"] == "" {
		return nil, nil
	}
	data, e := privateRead(filepath.Join(home, "engine", "egress.json"), 8192)
	if m.Version != 2 || e != nil || len(data) == 0 || digest(data) != m.Files["egress.json"] {
		return nil, fault(2, "повреждена политика выходов")
	}
	return data, nil
}

// PanelConfig is used only inside the trusted profile editor.
func (s *Store) PanelConfig(r Record, id string) ([]byte, error) {
	if id != r.Active && (r.Active != "" || id != r.Desired) {
		return nil, fault(3, "профиль изменился")
	}
	m, e := s.generation(id, r.Installation)
	if e != nil {
		return nil, e
	}
	data, e := privateRead(filepath.Join(s.root, "generations", id, "engine", "mihomo.yaml"), 8<<20)
	if e != nil || digest(data) != m.Files["mihomo.yaml"] {
		return nil, fault(3, "профиль повреждён")
	}
	return data, nil
}
