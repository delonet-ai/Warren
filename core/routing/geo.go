package routing

import (
	"slices"
	"strings"
)

// GeoFilter is configured by an administrator. The candidate list is derived
// from this generation, never accepted as part of a panel request.
type GeoFilter struct {
	Countries []string `json:"countries"`
	Catalog   bool     `json:"catalog,omitempty"`
}
type GeoPolicy struct {
	PathPolicy      *PathPolicy `json:"path_policy,omitempty"`
	Strategy        string      `json:"failover,omitempty"`
	Main            bool        `json:"main,omitempty"`
	GeoFilterConfig GeoFilter   `json:"filter"`
	Candidates      []string    `json:"candidates"`
	Auto            bool        `json:"auto"`
}

func CountryCode(s string) bool {
	// ISO 3166-1 alpha-2. In particular XX, T1 and placeholder codes are not countries.
	const codes = " AD AE AF AG AI AL AM AO AQ AR AS AT AU AW AX AZ BA BB BD BE BF BG BH BI BJ BL BM BN BO BQ BR BS BT BV BW BY BZ CA CC CD CF CG CH CI CK CL CM CN CO CR CU CV CW CX CY CZ DE DJ DK DM DO DZ EC EE EG EH ER ES ET FI FJ FK FM FO FR GA GB GD GE GF GG GH GI GL GM GN GP GQ GR GS GT GU GW GY HK HM HN HR HT HU ID IE IL IM IN IO IQ IR IS IT JE JM JO JP KE KG KH KI KM KN KP KR KW KY KZ LA LB LC LI LK LR LS LT LU LV LY MA MC MD ME MF MG MH MK ML MM MN MO MP MQ MR MS MT MU MV MW MX MY MZ NA NC NE NF NG NI NL NO NP NR NU NZ OM PA PE PF PG PH PK PL PM PN PR PS PT PW PY QA RE RO RS RU RW SA SB SC SD SE SG SH SI SJ SK SL SM SN SO SR SS ST SV SX SY SZ TC TD TF TG TH TJ TK TL TM TN TO TR TT TV TW TZ UA UG UM US UY UZ VA VC VE VG VI VN VU WF WS YE YT ZA ZM ZW "
	return len(s) == 2 && strings.Contains(codes, " "+s+" ")
}

func (f GeoFilter) validate() error {
	if f.Countries == nil || f.Catalog && len(f.Countries) == 0 {
		return invalid("geo", "для каталога выберите страны")
	}
	seen := map[string]bool{}
	for _, cc := range f.Countries {
		if !CountryCode(cc) || seen[cc] {
			return invalid("geo", "нужны уникальные двухбуквенные коды стран, например DE и KZ")
		}
		seen[cc] = true
	}
	return nil
}

// Resolve a dynamic pool on every edit, including endpoint import and release.
// No exit is lent to another protected group until shared channels are supported.
func (c CatalogPolicy) resolveGeo(m Model, settings []GroupSettings, verify bool) error {
	var free []string
	duplicateFree := false
	used := map[string]bool{}
	busy := map[string]bool{}
	for _, g := range m.Groups {
		for _, id := range g.Members {
			busy[c.Channels[id]] = true
		}
	}
	for _, ep := range m.Endpoints {
		if ep.TransitOnly {
			continue
		}
		ch := c.Channels[ep.ID]
		if ch == "" || used[ch] {
			duplicateFree = true
		}
		used[ch] = true
		if !busy[ch] {
			free = append(free, ep.ID)
		}
	}
	slices.Sort(free)
	catalog := ""
	for i := range settings {
		v := &settings[i]
		if v.Geo == nil {
			continue
		}
		f := v.Geo.GeoFilterConfig
		if err := f.validate(); err != nil {
			return err
		}
		strategy := v.Geo.Strategy
		if strategy != "" && strategy != "priority" && strategy != "latency" {
			return invalid("failover", "неизвестная стратегия резерва")
		}
		if len(f.Countries) == 0 && strategy == "" || v.ID == c.Main && len(f.Countries) != 0 {
			return invalid("geo", "фильтр доступен для AItools и пользовательских групп")
		}
		idx := slices.IndexFunc(m.Groups, func(g Group) bool { return g.ID == v.ID })
		if idx < 0 {
			return invalid("geo", "неизвестная группа")
		}
		g := m.Groups[idx]
		ids := slices.Clone(g.Members)
		auto := g.Mode == "urltest"
		if strategy != "" && !auto {
			return invalid("failover", "для управляемого резерва нужен автоматический режим")
		}
		if f.Catalog {
			if duplicateFree {
				return errGroupDuplicates
			}
			if !auto {
				return invalid("geo", "поиск по каталогу требует автовыбора")
			}
			if catalog != "" {
				return errGroupCatalog
			}
			catalog = v.ID
			ids = append(ids, free...)
		}
		allowed := v.Allowed
		if v.ID == c.Main {
			allowed = c.GeneralIPs
		} else if v.ID == c.Priority {
			allowed = c.PriorityIPs
		}
		if err := v.Geo.PathPolicy.validate(m, ids, allowed, strategy, f.Catalog); err != nil {
			return err
		}
		if len(ids) > 32 {
			return invalid("geo", "слишком большой пул для параллельных проверок (максимум 32)")
		}
		if verify {
			if (v.ID == c.Main) != v.Geo.Main || auto != v.Geo.Auto || !slices.Equal(ids, v.Geo.Candidates) {
				return conflict("состав географической группы изменился")
			}
		} else {
			v.Geo = &GeoPolicy{PathPolicy: v.Geo.PathPolicy, GeoFilterConfig: f, Candidates: ids, Auto: auto, Strategy: strategy, Main: v.ID == c.Main}
		}
	}
	return nil
}

func (p Prepared) WithGroupSettings(settings []GroupSettings) Prepared {
	p.geo = map[string]*GeoPolicy{}
	for _, g := range settings {
		if g.Geo != nil {
			p.geo[g.ID] = g.Geo
		}
	}
	return p
}

// Both transports are forced through a specific endpoint even while its
// client gate is closed. No wildcard bind, DNS lookup or group fallback.
func ControlPort(port int) int { return port + 1000 }
func GeoPorts(settings []GroupSettings) map[string]int {
	var ids []string
	for _, g := range settings {
		if g.Geo != nil {
			ids = append(ids, g.Geo.Candidates...)
		}
	}
	slices.Sort(ids)
	ports := map[string]int{}
	for i, id := range slices.Compact(ids) {
		ports[id] = 17000 + i*2
	}
	return ports
}
