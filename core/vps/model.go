// Package vps plans server assignments from local snapshots. It has no remote
// executor and does not read credentials or publish routing generations.
package vps

import (
	"encoding/base64"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"warren/core/routing"
)

const SchemaVersion = 1

// Inventory contains declarative objects and already observed facts. Only
// references to credential revisions are accepted, never credential material.
type Inventory struct {
	Unmanaged []string   `json:"unmanaged_endpoints"`
	Schema    int        `json:"schema_version"`
	Revision  uint64     `json:"revision"`
	Nodes     []Node     `json:"nodes"`
	Exits     []Exit     `json:"exits"`
	Paths     []Path     `json:"paths"`
	Bindings  []Binding  `json:"bindings"`
	Reserves  []Reserve  `json:"reserves"`
	Resources []Resource `json:"resources"`
}

type Node struct {
	ID              string `json:"node_id"`
	Address         string `json:"address"`
	HostKey         string `json:"host_key"`
	ObservedKey     string `json:"observed_key"`
	Revision        uint64 `json:"revision"`
	AdapterRevision uint64 `json:"adapter_revision"`
	Managed         bool   `json:"managed"`
	Reverse         bool   `json:"reverse"`
	OnDemand        bool   `json:"on_demand"`
}

type Exit struct {
	ID   string `json:"exit_id"`
	Node string `json:"exit_node_id"`
}

type Path struct {
	ID       string `json:"path_id"`
	Revision uint64 `json:"revision"`
	Kind     string `json:"kind"`
	Entry    string `json:"entry_node_id,omitempty"`
	Exit     string `json:"exit_id"`
}

type Binding struct {
	ID                 string `json:"binding_id"`
	Role               string `json:"role"`
	Endpoint           string `json:"endpoint_id"`
	Path               string `json:"path_id"`
	PathRevision       uint64 `json:"path_revision"`
	Exit               string `json:"exit_id"`
	CredentialRevision uint64 `json:"credential_revision"`
}

type Reserve struct {
	Group       string   `json:"group_id"`
	Primary     string   `json:"primary,omitempty"`
	Backup      string   `json:"backup,omitempty"`
	Order       []string `json:"order,omitempty"`
	AutoReturn  bool     `json:"auto_return,omitempty"`
	Preparation string   `json:"preparation"`
}

// Resource is an observation of a single slot, keyed by node and binding.
// A foreign or changed slot cannot be overwritten by a creation plan.
type Resource struct {
	Node    string `json:"node_id"`
	Binding string `json:"binding_id"`
	Managed bool   `json:"managed"`
	Version string `json:"version"`
}

var idPattern = regexp.MustCompile("^[a-z][a-z0-9-]{0,62}$")
var versionPattern = regexp.MustCompile("^[0-9a-f]{64}$")

func invalid(msg string) error  { return &routing.Error{Code: 2, Message: msg} }
func conflict(msg string) error { return &routing.Error{Code: 3, Message: msg} }

func Decode(data []byte) (Inventory, error) {
	var inv Inventory
	if err := routing.DecodeObject(data, &inv); err != nil {
		return Inventory{}, err
	}
	return inv, nil
}

// Unordered inventory lists are canonicalized on copies. Group member order
// in the routing model, in contrast, carries priority and must be preserved.
func ordered[T any](entries []T, key func(T) string) []T {
	out := slices.Clone(entries)
	slices.SortFunc(out, func(a, b T) int { return strings.Compare(key(a), key(b)) })
	return out
}

func (inv Inventory) normalized() Inventory {
	inv.Unmanaged = slices.Clone(inv.Unmanaged)
	slices.Sort(inv.Unmanaged)
	inv.Nodes = ordered(inv.Nodes, func(x Node) string { return x.ID })
	inv.Exits = ordered(inv.Exits, func(x Exit) string { return x.ID })
	inv.Paths = ordered(inv.Paths, func(x Path) string { return x.ID })
	inv.Bindings = ordered(inv.Bindings, func(x Binding) string { return x.ID })
	inv.Reserves = ordered(inv.Reserves, func(x Reserve) string { return x.Group + "/" + x.Primary + "/" + strings.Join(x.Order, ",") })
	inv.Resources = ordered(inv.Resources, func(x Resource) string { return x.Node + "/" + x.Binding })
	return inv
}

type catalog struct {
	nodes     map[string]Node
	exits     map[string]Exit
	paths     map[string]Path
	bindings  map[string]Binding
	endpoints map[string]routing.Endpoint
}

func (inv Inventory) validate(m routing.Model) (*catalog, error) {
	if inv.Schema != SchemaVersion || inv.Revision == 0 || inv.Unmanaged == nil || inv.Nodes == nil || inv.Exits == nil || inv.Paths == nil || inv.Bindings == nil || inv.Reserves == nil || inv.Resources == nil {
		return nil, invalid("Нужны версия каталога VPS, ревизия и все массивы снимка.")
	}
	if len(inv.Unmanaged) > 256 || len(inv.Nodes) > 256 || len(inv.Exits) > 256 || len(inv.Paths) > 256 || len(inv.Bindings) > 256 || len(inv.Reserves) > 64 || len(inv.Resources) > 512 {
		return nil, invalid("Превышен лимит объектов VPS.")
	}
	if err := routing.Validate(m); err != nil {
		return nil, err
	}
	c := &catalog{
		nodes: map[string]Node{}, exits: map[string]Exit{}, paths: map[string]Path{},
		bindings: map[string]Binding{}, endpoints: map[string]routing.Endpoint{},
	}
	addresses, keys := map[string]bool{}, map[string]bool{}
	for _, n := range inv.Nodes {
		ip, err := netip.ParseAddr(n.Address)
		key, errKey := base64.RawStdEncoding.Strict().DecodeString(strings.TrimPrefix(n.HostKey, "SHA256:"))
		if !idPattern.MatchString(n.ID) || c.nodes[n.ID].ID != "" || n.Revision == 0 || n.AdapterRevision == 0 || err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || addresses[n.Address] || n.OnDemand && !n.Reverse {
			return nil, invalid("Проверьте ID, IPv4, ревизии и возможности узлов VPS.")
		}
		if errKey != nil || len(key) != 32 || n.HostKey != "SHA256:"+base64.RawStdEncoding.EncodeToString(key) || keys[n.HostKey] || n.HostKey != n.ObservedKey {
			return nil, conflict("Ключ хоста VPS отсутствует, повторяется или изменился. Нужна отдельная сверка.")
		}
		addresses[n.Address], keys[n.HostKey] = true, true
		c.nodes[n.ID] = n
	}
	for _, e := range inv.Exits {
		if !idPattern.MatchString(e.ID) || c.exits[e.ID].ID != "" || c.nodes[e.Node].ID == "" {
			return nil, invalid("Повтор выхода или неизвестный конечный VPS.")
		}
		c.exits[e.ID] = e
	}
	for _, p := range inv.Paths {
		target := c.exits[p.Exit].Node
		if !idPattern.MatchString(p.ID) || c.paths[p.ID].ID != "" || p.Revision == 0 || target == "" {
			return nil, invalid("Проверьте ID, версию и конечный выход пути.")
		}
		switch p.Kind {
		case "direct":
			if p.Entry != "" {
				return nil, invalid("Путь к VPS без моста не допускает входной узел.")
			}
		case "hop", "reverse":
			if c.nodes[p.Entry].ID == "" || p.Entry == target {
				return nil, invalid("Мост и конечный VPS должны быть разными узлами.")
			}
			if p.Kind == "reverse" && (!c.nodes[target].Reverse || !c.nodes[p.Entry].Reverse) {
				return nil, conflict("Reverse не подтверждён на обоих узлах.")
			}
		default:
			return nil, invalid("Неизвестный тип пути к VPS.")
		}
		c.paths[p.ID] = p
	}
	if err := c.assign(m, inv.Bindings, inv.Reserves, inv.Unmanaged); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *catalog) assign(m routing.Model, bindings []Binding, reserves []Reserve, unmanaged []string) error {
	roles := map[string][]string{}
	groups := map[string]routing.Group{}
	credentials := map[string]int{}
	for _, e := range m.Endpoints {
		c.endpoints[e.ID] = e
		credentials[e.CredentialRef]++
	}
	for _, g := range m.Groups {
		groups[g.ID] = g
		for _, id := range g.Members {
			roles[id] = append(roles[id], g.ID)
		}
	}
	assigned := map[string]bool{}
	for _, b := range bindings {
		p, ep := c.paths[b.Path], c.endpoints[b.Endpoint]
		if !idPattern.MatchString(b.ID) || c.bindings[b.ID].ID != "" || p.ID == "" || b.PathRevision != p.Revision || b.Exit != p.Exit || b.CredentialRevision == 0 {
			return invalid("Назначению нужна уникальная привязка к текущей версии пути и выходу.")
		}
		if ep.ID == "" || ep.Via != "" || ep.TransitOnly || assigned[ep.ID] || credentials[ep.CredentialRef] != 1 || len(roles[ep.ID]) != 1 || roles[ep.ID][0] != b.Role {
			return conflict("Нужен отдельный вход роли без via, повторного назначения и общих реквизитов.")
		}
		target := c.exits[p.Exit].Node
		first := target
		if p.Entry != "" {
			first = p.Entry
		}
		if ep.Server != c.nodes[first].Address || !c.nodes[first].Managed || !c.nodes[target].Managed {
			return conflict("Адрес входа или право управления VPS не подтверждены.")
		}
		assigned[ep.ID] = true
		c.bindings[b.ID] = b
	}
	// Do not silently downgrade an endpoint to an import if a binding
	// disappeared from a partial inventory snapshot.
	for _, id := range unmanaged {
		if assigned[id] || c.endpoints[id].ID == "" {
			return invalid("Повтор или неизвестное готовое подключение.")
		}
		assigned[id] = true
	}
	if len(assigned) != len(c.endpoints) {
		return conflict("Неполный снимок назначений. Проверьте все подключения профиля.")
	}
	seen := map[string]bool{}
	for _, r := range reserves {
		ids := r.Order
		if ids == nil {
			ids = []string{r.Primary, r.Backup}
		} else if r.Primary != "" || r.Backup != "" {
			return invalid("Задайте один способ описания порядка путей.")
		}
		if len(ids) < 1 || len(ids) > 3 || len(ids) == 1 && r.AutoReturn || groups[r.Group].Mode != "select" {
			return conflict("Укажите от одного до трёх путей в группе select.")
		}
		if r.Preparation != "hot" && r.Preparation != "on_demand" {
			return invalid("Неизвестный способ подготовки резерва.")
		}
		kinds := map[string]bool{}
		target := c.bindings[ids[0]].Exit
		key := r.Group + "/" + target
		for _, id := range ids {
			b := c.bindings[id]
			path := c.paths[b.Path]
			if seen[key] || path.ID == "" || b.Role != r.Group || path.Exit != target || kinds[path.Kind] {
				return conflict("Пути одного VPS требуют разные способы подключения, одну группу и один конечный выход.")
			}
			kinds[path.Kind] = true
		}
		if r.Preparation == "on_demand" {
			a, b := c.paths[c.bindings[r.Primary].Path], c.paths[c.bindings[r.Backup].Path]
			if r.Order != nil || r.AutoReturn || a.Kind != "hop" || b.Kind != "reverse" || a.Entry != b.Entry || !c.nodes[c.exits[target].Node].OnDemand {
				return conflict("Для архивной симуляции по запросу нужна поддерживаемая пара Hop и Reverse.")
			}
		}
		seen[key] = true
	}
	return nil
}
