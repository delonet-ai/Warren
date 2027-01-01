package routing

import "slices"

// Only profiles containing personal selections need v2. Adding the first
// selection and returning the last one never renumber existing rules.
func (m *Model) SyncSelectionSchema() {
	m.SchemaVersion = SchemaVersion
	for _, r := range m.Rules {
		if r.Phase == "override" {
			m.SchemaVersion = SelectionSchema
			return
		}
	}
}

func validateSelections(m Model, lists map[string]List) error {
	refs := make(map[string][]Rule)
	for _, r := range m.Rules {
		if (r.OverrideOf != nil) != (r.Phase == "override") {
			return invalid("override_of", "источник нужен только для личной выборки")
		}
		refs[r.ListRef] = append(refs[r.ListRef], r)
	}
	found := false
	for _, r := range m.Rules {
		if r.OverrideOf == nil {
			continue
		}
		found = true
		source := *r.OverrideOf
		parent, copy := refs[source], lists[r.ListRef]
		if len(parent) != 1 || parent[0].Action != "route" || parent[0].OverrideOf != nil || len(parent[0].SourceCIDRs) != 0 ||
			lists[source].Kind != copy.Kind || copy.Kind == "domain-regex" || copy.Owner != "user" ||
			r.Owner != "user" || len(r.SourceCIDRs) != 0 || len(refs[r.ListRef]) != 1 {
			return invalid("override_of", "выборке нужен один исходный список того же типа с общим маршрутом")
		}
	}
	if found != (m.SchemaVersion == SelectionSchema) {
		return invalid("schema_version", "версия 2 нужна только для профиля с личными выборками")
	}
	return nil
}

// Reorder requires a complete permutation of one level. A filtered list in
// the UI must not silently demote a hidden rule or cross a safety boundary.
func (m *Model) Reorder(ids []string) error {
	if len(ids) < 2 {
		return invalid("rule_order", "укажите полный порядок уровня")
	}
	i := slices.IndexFunc(m.Rules, func(r Rule) bool { return r.ID == ids[0] })
	if i < 0 {
		return invalid("rule_order", "правило не найдено")
	}
	phase := m.Rules[i].Phase
	if phase != "override" && phase != "priority" && phase != "normal" {
		return invalid("rule_order", "уровень защищён")
	}
	index := map[string]int{}
	for i, r := range m.Rules {
		if r.Phase == phase {
			index[r.ID] = i
		}
	}
	if len(index) != len(ids) {
		return invalid("rule_order", "изменился состав уровня")
	}
	order := make([]int, len(ids))
	for i, id := range ids {
		k, ok := index[id]
		if !ok {
			return invalid("rule_order", "повтор или правило другого уровня")
		}
		order[i] = k
		delete(index, id)
	}
	for i, k := range order {
		m.Rules[k].Order = new(i)
	}
	return nil
}
