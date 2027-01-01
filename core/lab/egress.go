package lab

import (
	"path/filepath"
	"slices"

	"warren/core/routing"
	"warren/core/state"
)

// The physical binding, LAN scope and primary group never change in the UI.
type exitPolicy struct {
	Settings []routing.GroupSettings `json:"groups,omitempty"`
	Feeds    []subscription          `json:"feeds,omitempty"`
	General  []string                `json:"general"`
	AI       []string                `json:"ai,omitempty"`
	Priority string                  `json:"priority,omitempty"`
}

func (p *PersistentBackend) forGeneration(id string) (*PersistentBackend, error) {
	if id == "" {
		return p, nil
	}
	data, e := state.ExitPolicy(p.root, id, p.binding.Installation)
	if e != nil || data == nil {
		return p, e
	}
	var x exitPolicy
	if routing.DecodeObject(data, &x) != nil {
		return nil, failure(2, "неверная политика выходов")
	}
	scoped := *p
	scoped.feeds = x.Feeds
	scoped.settings = x.Settings
	if x.Settings != nil {
		seen := map[string]bool{}
		if len(x.Settings) == 0 || len(x.Settings) > 64 {
			return nil, failure(2, "неверное число групп")
		}
		for _, g := range x.Settings {
			if seen[g.ID] || !routingID.MatchString(g.ID) || g.Name == "" {
				return nil, failure(2, "неверная политика группы")
			}
			seen[g.ID] = true
			if g.ID != p.binding.ProbeGroup && g.ID != x.Priority && !g.Follow && g.ViVPN == nil && routing.ValidateEgressIPs(g.Allowed) != nil {
				return nil, failure(2, "неверные IP группы")
			}
		}
		if !seen[p.binding.ProbeGroup] || x.Priority != "" && !seen[x.Priority] {
			return nil, failure(2, "неполная политика групп")
		}
	}
	b := &scoped.binding
	b.ExpectedIPv4, b.ExpectedIPv4s = "", x.General
	b.PriorityGroup, b.PriorityIPv4s = x.Priority, x.AI
	if e = b.validate(); e != nil {
		return nil, e
	}
	return &scoped, nil
}

func (p *PersistentBackend) runningPolicy() (*PersistentBackend, error) {
	x, e := p.engineInstance()
	if e != nil || x == nil || !x.Running {
		return nil, failure(4, "движок недоступен")
	}
	return p.forGeneration(filepath.Base(x.Command[2]))
}

// Assign loopback ports deterministically from the same immutable generation
// used by the compiler, editor and supervisor.
func customIDs(b Binding, settings []routing.GroupSettings) []string {
	var ids []string
	for _, g := range settings {
		if !g.Follow && (g.ID != b.ProbeGroup || g.Geo != nil && g.Geo.Main) && g.ID != b.PriorityGroup {
			ids = append(ids, g.ID)
		}
	}
	slices.Sort(ids)
	return ids
}

func catalogPolicy(b Binding, settings []routing.GroupSettings, channels map[string]string) (routing.CatalogPolicy, error) {
	ips, e := b.expectedExits()
	if e != nil {
		return routing.CatalogPolicy{}, e
	}
	return routing.CatalogPolicy{Main: b.ProbeGroup, Priority: b.PriorityGroup, GeneralIPs: ips, PriorityIPs: b.PriorityIPv4s, Settings: settings, Channels: channels}, nil
}

func validateManagedScope(m routing.Model, b Binding) error {
	routed := false
	for _, r := range m.Rules {
		if r.Phase == "device" && !slices.Equal(r.SourceCIDRs, b.Sources) {
			return failure(2, "неверная область полного туннеля")
		}
		if r.Action == "route" {
			routed = true
		}
	}
	if !routed {
		return failure(2, "нужен хотя бы один маршрут через группу")
	}
	return nil
}
