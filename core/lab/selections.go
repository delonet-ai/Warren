package lab

import (
	"slices"
	"strings"

	"warren/core/routing"
)

type listSelection struct {
	ID      string   `json:"id"`
	From    string   `json:"from"`
	Group   string   `json:"group"`
	Entries []string `json:"entries"`
}

// A selection is a copy of canonical rows, never a subtraction from a
// provider. A refresh can therefore neither reclaim nor erase a selection.
func (ed *editor) selectEntries(x listSelection) error {
	m := &ed.model
	i := slices.IndexFunc(m.Lists, func(l routing.List) bool { return l.ID == x.From })
	if i < 0 || m.Lists[i].Kind == "domain-regex" || ed.group(x.Group) == nil || len(x.Entries) == 0 {
		return panelError("Проверьте источник, выбранные строки и группу")
	}
	rows := ed.contents[x.From]
	for _, v := range x.Entries {
		if _, ok := slices.BinarySearch(rows, v); !ok {
			return panelError("Выбранной строки больше нет в источнике")
		}
	}
	// Reuse list creation checks, then assign the independent override order.
	if err := ed.lists([]PanelList{{ID: x.ID, Kind: m.Lists[i].Kind, Phase: "normal", Operation: "create", Text: strings.Join(x.Entries, "\n")}}); err != nil {
		return err
	}
	r := &m.Rules[len(m.Rules)-1]
	order := 0
	for _, v := range m.Rules {
		if v.Phase == "override" {
			order = max(order, *v.Order+1)
		}
	}
	r.Phase, r.OverrideOf, r.GroupRef, r.Order = "override", &x.From, x.Group, &order
	return nil
}

func selectionPage(m routing.Model, p routing.Prepared, id string, offset int, filter, other string) (map[string]any, error) {
	var rows []string
	if other != "" {
		var err error
		rows, err = p.Intersections(id, other)
		if err != nil {
			return nil, err
		}
	} else {
		rows = p.Entries(id)
	}
	if filter != "" {
		filter = strings.ToLower(filter)
		rows = slices.DeleteFunc(rows, func(v string) bool { return !strings.Contains(strings.ToLower(v), filter) })
	}
	if len(rows) == 0 && offset == 0 {
		return map[string]any{"entries": []string{}, "total": 0, "next": 0}, nil
	}
	page, err := panelPage(rows, offset)
	if err != nil || other != "" {
		return page, err
	}
	for _, r := range m.Rules {
		if r.ListRef != id || r.OverrideOf == nil {
			continue
		}
		var missing []int
		for i, v := range page["entries"].([]string) {
			if !p.HasEntry(*r.OverrideOf, v) {
				missing = append(missing, i)
			}
		}
		page["missing"] = missing
		break
	}
	return page, nil
}

func routeEffects(before routing.Prepared, next *Split) []routing.Effect {
	b := next.binding
	if len(b.Sources) != 1 || len(b.Interfaces) != 1 {
		return nil
	}
	source, err := b.exampleSource()
	if err != nil {
		return nil
	}
	return before.CompareLists(next.prepared, routing.Query{Source: source, Interface: b.Interfaces[0]})
}
