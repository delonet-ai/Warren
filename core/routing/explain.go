package routing

import (
	"net/netip"
	"slices"
	"strings"
)

type Query struct {
	Source      string `json:"source"`
	Interface   string `json:"interface"`
	Domain      string `json:"domain,omitempty"`
	Destination string `json:"destination,omitempty"`
}
type Decision struct {
	State          string   `json:"state"`
	RuleID         string   `json:"rule_id,omitempty"`
	Action         string   `json:"action,omitempty"`
	GroupRef       string   `json:"group_ref,omitempty"`
	UncertainRules []string `json:"uncertain_rules,omitempty"`
	Reason         string   `json:"reason"`
	Basis          string   `json:"basis"`
}

func containsCIDR(cidrs []string, addr netip.Addr) bool {
	for _, s := range cidrs {
		p, e := netip.ParsePrefix(s)
		if e == nil && p.Contains(addr) {
			return true
		}
	}
	return false
}

// Inspection keeps the strict decision separate from the first match
// assuming missing facts (e.g. a hostname on a shared IP) stay unavailable.
// Only IDs are public, never list contents or the query.
type Inspection struct {
	Conflict    bool      `json:"conflict,omitempty"`
	Decision    Decision  `json:"decision"`
	Matches     []string  `json:"matches,omitempty"`
	Conditional *Decision `json:"conditional,omitempty"`
}

func (p Prepared) Explain(q Query) (Decision, error) {
	trace, err := p.inspect(q, false)
	return trace.Decision, err
}

func (p Prepared) Inspect(q Query) (Inspection, error) {
	return p.inspect(q, true)
}

func (p Prepared) inspect(q Query, all bool) (Inspection, error) {
	trace := Inspection{Decision: Decision{Basis: "desired-model-only"}}
	result := &trace.Decision
	if (p.model.SchemaVersion != SchemaVersion && p.model.SchemaVersion != SelectionSchema) || p.snapshots == nil {
		return trace, invalid("model", "для explain нужен результат Load")
	}
	src, e := netip.ParseAddr(q.Source)
	if e != nil || !src.Is4() {
		return trace, invalid("source", "нужен IPv4")
	}
	if q.Interface == "" {
		if len(p.model.Settings.SourceInterfaces) == 1 {
			q.Interface = p.model.Settings.SourceInterfaces[0]
		} else {
			result.State = "unknown"
			result.Reason = "не указан входной интерфейс"
			return trace, nil
		}
	}
	rules := p.model.Rules
	device := false
	for _, d := range p.model.Settings.Devices {
		if d.Source == src.String()+"/32" && ((d.Peer != "" && q.Interface == "awg0") || (d.Peer == "" && slices.Contains(p.model.Settings.SourceInterfaces, q.Interface))) {
			rules = deviceRules(p.model, d)
			device = true
			break
		}
	}
	if !device && (!slices.Contains(p.model.Settings.SourceInterfaces, q.Interface) || !containsCIDR(p.model.Settings.ManagedSources, src)) {
		result.State = "unmanaged"
		result.Reason = "источник вне области перехвата Warren"
		return trace, nil
	}
	var dst netip.Addr
	if q.Destination != "" {
		dst, e = netip.ParseAddr(q.Destination)
		if e != nil || !dst.Is4() {
			return trace, invalid("destination", "нужен IPv4")
		}
	}
	if q.Domain != "" {
		q.Domain, e = domain(q.Domain)
		if e != nil {
			return trace, invalid("domain", "неверное DNS-имя")
		}
	}
	unknown := []string{}
	for _, r := range rules {
		if len(r.SourceCIDRs) > 0 && !containsCIDR(r.SourceCIDRs, src) {
			continue
		}
		if r.ListRef != "" {
			s, ok := p.snapshots[r.ListRef]
			if !ok || s.ID != r.ListRef || s.Count != len(s.Entries) {
				return trace, invalid("snapshots", "для explain нужен результат Load, не metadata прежнего плана")
			}
			matched := false
			if s.Kind != "ipv4-cidr" {
				if q.Domain == "" {
					if s.Count > 0 && result.State == "" {
						unknown = append(unknown, r.ID)
					}
					continue
				}
				matched = s.matchesDomain(q.Domain)
			} else {
				if !dst.IsValid() {
					if s.Count > 0 && result.State == "" {
						unknown = append(unknown, r.ID)
					}
					continue
				}
				matched = s.matchesIP(dst)
			}
			if !matched {
				continue
			}
		}
		if all {
			trace.Matches = append(trace.Matches, r.ID)
		}
		if result.State != "" {
			if result.GroupRef != r.GroupRef || result.Action != r.Action {
				trace.Conflict = true
			}
			continue
		}
		result.State = "matched"
		result.RuleID = r.ID
		result.Action = r.Action
		result.GroupRef = r.GroupRef
		result.Reason = "первое совпавшее правило; доступность выхода и системные LAN-исключения не проверялись"
		for _, group := range p.model.Groups {
			if !device && group.ID == r.GroupRef && group.ViVPN != nil && !slices.Contains(group.ViVPN.Clients, src.String()) {
				result.Action = "block"
				result.GroupRef = ""
				result.Reason = "Устройство не разрешено в группе ViVPN."
			}
		}
		if !all {
			break
		}
	}
	if result.State == "" {
		result.State = "matched"
		result.RuleID = "final"
		result.Action = p.model.Settings.FinalAction
		result.Reason = "совпадений пользовательских правил нет; системные LAN-исключения не проверялись"
	}
	if len(unknown) > 0 {
		first := *result
		trace.Conditional = &first
		*result = Decision{Basis: first.Basis, State: "unknown", UncertainRules: unknown, Reason: "для более приоритетных правил не хватает домена или IP назначения"}
		if first.RuleID == "final" {
			result.Reason = "не хватает домена или IP назначения"
		}
	}
	return trace, nil
}

// Provider files are canonical and sorted. Avoid rebuilding a large map
// on every trace when the input came from a stored generation.
func (s Snapshot) contains(entry string) bool {
	if s.lookup != nil {
		return s.lookup[entry]
	}
	_, ok := slices.BinarySearch(s.Entries, entry)
	return ok
}

func (p Prepared) HasEntry(id, entry string) bool {
	return p.snapshots[id].contains(entry)
}

func (s Snapshot) matchesDomain(name string) bool {
	if s.Kind == "domain-regex" {
		for _, pattern := range s.patterns {
			if pattern.MatchString(name) {
				return true
			}
		}
		return false
	}
	if s.Kind == "domain-exact" {
		return s.contains(name)
	}
	for {
		if s.contains(name) {
			return true
		}
		dot := strings.IndexByte(name, '.')
		if dot < 0 {
			return false
		}
		name = name[dot+1:]
	}
}
func (s Snapshot) matchesIP(addr netip.Addr) bool {
	return s.covers(addr, 32)
}
func (s Snapshot) covers(addr netip.Addr, bits int) bool {
	for ; bits >= 0; bits-- {
		if s.contains(netip.PrefixFrom(addr, bits).Masked().String()) {
			return true
		}
	}
	return false
}
