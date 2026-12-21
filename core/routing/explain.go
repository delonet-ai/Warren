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
func (p Prepared) Explain(q Query) (Decision, error) {
	result := Decision{Basis: "desired-model-only"}
	if p.model.SchemaVersion != 1 || p.snapshots == nil {
		return result, invalid("model", "для explain нужен результат Load")
	}
	src, e := netip.ParseAddr(q.Source)
	if e != nil || !src.Is4() {
		return result, invalid("source", "нужен IPv4")
	}
	if q.Interface == "" {
		if len(p.model.Settings.SourceInterfaces) == 1 {
			q.Interface = p.model.Settings.SourceInterfaces[0]
		} else {
			result.State = "unknown"
			result.Reason = "не указан входной интерфейс"
			return result, nil
		}
	}
	if !slices.Contains(p.model.Settings.SourceInterfaces, q.Interface) || !containsCIDR(p.model.Settings.ManagedSources, src) {
		result.State = "unmanaged"
		result.Reason = "источник вне области перехвата Warren"
		return result, nil
	}
	var dst netip.Addr
	if q.Destination != "" {
		dst, e = netip.ParseAddr(q.Destination)
		if e != nil || !dst.Is4() {
			return result, invalid("destination", "нужен IPv4")
		}
	}
	if q.Domain != "" {
		q.Domain, e = domain(q.Domain)
		if e != nil {
			return result, invalid("domain", "неверное DNS-имя")
		}
	}
	unknown := []string{}
	for _, r := range p.model.Rules {
		if len(r.SourceCIDRs) > 0 && !containsCIDR(r.SourceCIDRs, src) {
			continue
		}
		if r.ListRef != "" {
			s, ok := p.snapshots[r.ListRef]
			if !ok || s.ID != r.ListRef || s.Count != len(s.Entries) {
				return result, invalid("snapshots", "для explain нужен результат Load, не metadata прежнего плана")
			}
			matched := false
			if s.Kind != "ipv4-cidr" {
				if q.Domain == "" {
					if s.Count > 0 {
						unknown = append(unknown, r.ID)
					}
					continue
				}
				matched = s.matchesDomain(q.Domain)
			} else {
				if !dst.IsValid() {
					if s.Count > 0 {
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
		if len(unknown) > 0 {
			result.State = "unknown"
			result.UncertainRules = unknown
			result.Reason = "для более приоритетных правил не хватает домена или IP назначения"
			return result, nil
		}
		result.State = "matched"
		result.RuleID = r.ID
		result.Action = r.Action
		result.GroupRef = r.GroupRef
		result.Reason = "первое совпавшее правило; доступность выхода и системные LAN-исключения не проверялись"
		return result, nil
	}
	if len(unknown) > 0 {
		result.State = "unknown"
		result.UncertainRules = unknown
		result.Reason = "не хватает домена или IP назначения"
		return result, nil
	}
	result.State = "matched"
	result.RuleID = "final"
	result.Action = p.model.Settings.FinalAction
	result.Reason = "совпадений пользовательских правил нет; системные LAN-исключения не проверялись"
	return result, nil
}

func (s Snapshot) index() map[string]bool {
	if s.lookup != nil {
		return s.lookup
	}
	m := map[string]bool{}
	for _, entry := range s.Entries {
		m[entry] = true
	}
	return m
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
	index := s.index()
	if s.Kind == "domain-exact" {
		return index[name]
	}
	for {
		if index[name] {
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
	index := s.index()
	for bits := 32; bits >= 0; bits-- {
		if index[netip.PrefixFrom(addr, bits).Masked().String()] {
			return true
		}
	}
	return false
}
