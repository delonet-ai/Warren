package routing

import "slices"

// ExitPath binds a single catalog endpoint to its expected public IPv4.
// Paths are ordered by group membership. The same IPv4 is one egress.
// Direct is a VLESS endpoint, never the router's WAN.
type ExitPath struct {
	Endpoint string `json:"endpoint"`
	Kind     string `json:"kind"`
	IPv4     string `json:"ipv4"`
}
type PathPolicy struct {
	Paths      []ExitPath `json:"paths"`
	AutoReturn bool       `json:"auto_return,omitempty"`
}

func (p *PathPolicy) Address(id string) string {
	if p != nil {
		for _, path := range p.Paths {
			if path.Endpoint == id {
				return path.IPv4
			}
		}
	}
	return ""
}
func (p *PathPolicy) validate(m Model, ids, allowed []string, strategy string, dynamic bool) error {
	if p == nil {
		return nil
	}
	if strategy != "priority" || dynamic || len(p.Paths) == 0 || len(p.Paths) != len(ids) {
		return invalid("path_policy", "Укажите пути для всех участников фиксированного пула с резервом по приоритету.")
	}
	seen := map[string]bool{}
	entries := map[string][]string{}
	for i, x := range p.Paths {
		key := x.IPv4 + "/" + x.Kind
		if x.Endpoint != ids[i] || !slices.Contains(allowed, x.IPv4) || !slices.Contains([]string{"direct", "hop", "reverse"}, x.Kind) {
			return invalid("path_policy", "Проверьте порядок путей, допустимые IPv4 и способ подключения к каждому VPS.")
		}
		index := slices.IndexFunc(m.Endpoints, func(ep Endpoint) bool { return ep.ID == x.Endpoint })
		if index < 0 {
			return invalid("path_policy", "Нет подключения в каталоге.")
		}
		ep := m.Endpoints[index]
		if ep.TransitOnly || x.Kind == "direct" && (ep.Via != "" || ep.Server != x.IPv4) || x.Kind == "reverse" && ep.Via != "" {
			return invalid("path_policy", "Для прямого VLESS нужен адрес конечного VPS без моста. Для Reverse нужен отдельный вход без via.")
		}
		if x.Kind != "hop" {
			if seen[key] {
				return invalid("path_policy", "Для одного IPv4 выхода допустимы один Direct и один Reverse.")
			}
			seen[key] = true
			continue
		}
		// A managed link dials M directly. A chained link dials the
		// transit endpoint first. Different ports on one M share its fate.
		entry := ep.Server
		if ep.Via != "" {
			j := slices.IndexFunc(m.Endpoints, func(e Endpoint) bool { return e.ID == ep.Via && e.TransitOnly })
			if j < 0 {
				return invalid("path_policy", "Нет транзитного узла Hop в каталоге.")
			}
			entry = m.Endpoints[j].Server
		}
		for _, other := range entries[x.IPv4] {
			if entry == other || !ipv4(entry) || !ipv4(other) || entry == x.IPv4 || other == x.IPv4 {
				return invalid("path_policy", "Для нескольких Hop к одному выходу нужны разные IPv4 входов, отличные от адреса выхода.")
			}
		}
		entries[x.IPv4] = append(entries[x.IPv4], entry)
	}
	return nil
}
