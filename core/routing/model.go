// Package routing implements the offline routing model. It never opens network
// sockets, invokes an engine, or applies firewall or routing changes.
package routing

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	SchemaVersion     = 1
	SelectionSchema   = 2
	MaxModelBytes     = 1 << 20
	MaxListBytes      = 8 << 20
	MaxTotalListBytes = 32 << 20
	CompilerVersion   = "0.2.1"
	EngineVersion     = "v1.19.34"
)

type Error struct {
	Code    int
	Message string
}

func (e *Error) Error() string            { return e.Message }
func invalid(field, message string) error { return &Error{2, field + ": " + message} }
func conflict(message string) error       { return &Error{3, message} }
func unavailable(message string) error    { return &Error{4, message} }
func ExitCode(err error) int {
	if e, ok := err.(*Error); ok {
		return e.Code
	}
	return 4
}

type Model struct {
	SchemaVersion int        `json:"schema_version"`
	Settings      Settings   `json:"settings"`
	Endpoints     []Endpoint `json:"endpoints"`
	Groups        []Group    `json:"groups"`
	Lists         []List     `json:"lists"`
	Rules         []Rule     `json:"rules"`
}
type Settings struct {
	Devices          []DeviceAccess `json:"devices,omitempty"`
	SourceInterfaces []string       `json:"source_interfaces"`
	ManagedSources   []string       `json:"managed_sources"`
	FinalAction      string         `json:"final_action"`
	BlockIPv6        bool           `json:"block_ipv6_on_source_interfaces"`
	DNS              DNS            `json:"dns"`
}
type DNS struct {
	Bootstrap   []string `json:"bootstrap_nameservers"`
	Nameservers []string `json:"nameservers"`
}
type Endpoint struct {
	ID            string `json:"id"`
	Owner         string `json:"owner"`
	Type          string `json:"type"`
	Server        string `json:"server"`
	Port          int    `json:"port"`
	CredentialRef string `json:"credential_ref"`
	Via           string `json:"via,omitempty"`
	TransitOnly   bool   `json:"transit_only,omitempty"`
}
type Group struct {
	ViVPN         *ViVPNPolicy `json:"vivpn,omitempty"`
	ID            string       `json:"id"`
	Owner         string       `json:"owner"`
	Mode          string       `json:"mode"`
	Members       []string     `json:"members"`
	OnUnavailable string       `json:"on_unavailable"`
	ProbeURL      string       `json:"probe_url,omitempty"`
	Interval      *int         `json:"interval_seconds,omitempty"`
	Timeout       *int         `json:"timeout_ms,omitempty"`
}
type List struct {
	ID      string `json:"id"`
	Owner   string `json:"owner"`
	Kind    string `json:"kind"`
	PathRef string `json:"path_ref"`
}
type Rule struct {
	OverrideOf  *string  `json:"override_of,omitempty"`
	ID          string   `json:"id"`
	Owner       string   `json:"owner"`
	Phase       string   `json:"phase"`
	Order       *int     `json:"order"`
	ListRef     string   `json:"list_ref,omitempty"`
	SourceCIDRs []string `json:"source_cidrs,omitempty"`
	Action      string   `json:"action"`
	GroupRef    string   `json:"group_ref,omitempty"`
}

var idPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
var ifacePattern = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,15}$`)
var phases = map[string]int{"block": 0, "exclusion": 1, "override": 2, "priority": 3, "device": 4, "normal": 5}

// strictJSON rejects duplicate keys (including escaped duplicates), nulls,
// excessive nesting, unknown fields, trailing values and malformed UTF-8.
func strictJSON(data []byte, dst any, nullable ...string) error {
	if !utf8.Valid(data) {
		return fmt.Errorf("неверная кодировка UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	var value func(int, string) error
	value = func(depth int, field string) error {
		if depth > 64 {
			return fmt.Errorf("слишком глубокая структура JSON")
		}
		t, e := d.Token()
		if e != nil {
			return fmt.Errorf("неверный JSON")
		}
		if t == nil {
			if len(nullable) == 1 && depth == 1 && field == nullable[0] {
				return nil
			}
			return fmt.Errorf("null не поддерживается")
		}
		delim, ok := t.(json.Delim)
		if !ok {
			return nil
		}
		if delim == '{' {
			seen := map[string]bool{}
			for d.More() {
				k, e := d.Token()
				if e != nil {
					return fmt.Errorf("неверный JSON")
				}
				s, ok := k.(string)
				if !ok || seen[s] {
					return fmt.Errorf("повтор ключа JSON")
				}
				seen[s] = true
				if e = value(depth+1, s); e != nil {
					return e
				}
			}
		} else if delim == '[' {
			for d.More() {
				if e = value(depth+1, ""); e != nil {
					return e
				}
			}
		} else {
			return fmt.Errorf("неверный JSON")
		}
		_, e = d.Token()
		return e
	}
	if e := value(0, ""); e != nil {
		return e
	}
	if _, e := d.Token(); e != io.EOF {
		return fmt.Errorf("лишнее значение JSON")
	}
	var raw any
	if e := json.Unmarshal(data, &raw); e != nil {
		return fmt.Errorf("неверный JSON")
	}
	if e := exactFields(raw, reflect.TypeOf(dst)); e != nil {
		return e
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if e := d.Decode(dst); e != nil {
		return fmt.Errorf("неизвестное поле или неверный тип JSON")
	}
	return nil
}

// encoding/json accepts case-insensitive aliases, even with DisallowUnknownFields.
// Match exact tags first so Settings/settings cannot write the same field twice.
func exactFields(raw any, typ reflect.Type) error {
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if raw == nil {
		return nil
	}
	switch typ.Kind() {
	case reflect.Struct:
		values, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("неверный тип JSON")
		}
		fields := map[string]reflect.Type{}
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			tag := strings.Split(f.Tag.Get("json"), ",")[0]
			if tag != "" && tag != "-" {
				fields[tag] = f.Type
			}
		}
		for key, value := range values {
			field, ok := fields[key]
			if !ok {
				return fmt.Errorf("неизвестное поле JSON")
			}
			if e := exactFields(value, field); e != nil {
				return e
			}
		}
	case reflect.Slice:
		values, ok := raw.([]any)
		if !ok {
			return fmt.Errorf("ожидался массив JSON")
		}
		for _, v := range values {
			if e := exactFields(v, typ.Elem()); e != nil {
				return e
			}
		}
	}
	return nil
}
func Decode(data []byte) (Model, error) {
	var m Model
	if len(data) > MaxModelBytes {
		return m, invalid("model", "превышен лимит 1 MiB")
	}
	if e := strictJSON(data, &m); e != nil {
		return m, invalid("model", e.Error())
	}
	// Required collections must be present even when empty.
	if m.Endpoints == nil || m.Groups == nil || m.Lists == nil || m.Rules == nil {
		return m, invalid("model", "обязательные массивы отсутствуют")
	}
	if e := Validate(m); e != nil {
		return m, e
	}
	return normalize(m), nil
}
func identity(id, owner, field string, seen map[string]bool) error {
	if !idPattern.MatchString(id) {
		return invalid(field+".id", "неверный ID")
	}
	if seen[id] {
		return invalid(field+".id", "повтор ID")
	}
	seen[id] = true
	if owner != "user" && owner != "profiles" && owner != "import" {
		return invalid(field+".owner", "неизвестный владелец")
	}
	return nil
}
func domain(s string) (string, error) {
	s = strings.ToLower(strings.TrimSuffix(s, "."))
	if len(s) == 0 || len(s) > 253 {
		return "", fmt.Errorf("неверное DNS-имя")
	}
	if _, e := netip.ParseAddr(s); e == nil {
		return "", fmt.Errorf("ожидалось DNS-имя, получен IP")
	}
	for _, label := range strings.Split(s, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", fmt.Errorf("неверное DNS-имя")
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return "", fmt.Errorf("неверное ASCII DNS-имя")
			}
		}
	}
	return s, nil
}

// DNSAddress accepts only bare IPv4 or the literal HTTPS DNS endpoint.
// No userinfo, fragments, skip-cert-verify flags or name bootstrap cycles.
func DNSAddress(server string) (netip.Addr, error) {
	if v, ok := strings.CutPrefix(server, "https://"); ok {
		ip, ok := strings.CutSuffix(v, "/dns-query")
		if !ok {
			return netip.Addr{}, invalid("dns", "нужен путь /dns-query")
		}
		server = ip
	}
	if !ipv4(server) {
		return netip.Addr{}, invalid("dns", "нужен IPv4")
	}
	return netip.ParseAddr(server)
}

func ipv4(s string) bool { a, e := netip.ParseAddr(s); return e == nil && a.Is4() && a.String() == s }
func prefixes(values []string, field string) error {
	seen := map[string]bool{}
	for _, s := range values {
		p, e := netip.ParsePrefix(s)
		if e != nil || !p.Addr().Is4() || p.Masked().String() != s || seen[s] {
			return invalid(field, "ожидались уникальные канонические IPv4 CIDR")
		}
		seen[s] = true
	}
	return nil
}
func probeURL(s string) bool {
	u, e := url.Parse(s)
	return e == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && u.Opaque == ""
}
func safeRef(s string) bool {
	if s == "" || strings.HasPrefix(s, "/") || strings.Contains(s, "\\") {
		return false
	}
	for _, part := range strings.Split(s, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
		for _, c := range part {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._-", c)) {
				return false
			}
		}
	}
	return true
}
func Validate(m Model) error {
	if m.Endpoints == nil || m.Groups == nil || m.Lists == nil || m.Rules == nil {
		return invalid("model", "нужны все массивы объектов")
	}
	if m.SchemaVersion != SchemaVersion && m.SchemaVersion != SelectionSchema {
		return invalid("schema_version", "поддерживаются версии 1 и 2")
	}
	if len(m.Endpoints) > 256 || len(m.Groups) > 64 || len(m.Lists) > 256 || len(m.Rules) > 4096 {
		return invalid("model", "превышен бюджет объектов")
	}
	s := m.Settings
	if len(s.SourceInterfaces) == 0 || len(s.ManagedSources) == 0 || s.FinalAction != "direct" || !s.BlockIPv6 {
		return invalid("settings", "нужны источники, final=direct и явная блокировка IPv6 на входных интерфейсах")
	}
	seen := map[string]bool{}
	for _, v := range s.SourceInterfaces {
		if !ifacePattern.MatchString(v) || v == "lo" || seen[v] {
			return invalid("source_interfaces", "неверный или повторный интерфейс")
		}
		seen[v] = true
	}
	if e := prefixes(s.ManagedSources, "managed_sources"); e != nil {
		return e
	}
	coverage := managedCoverage(s.ManagedSources)
	for index, v := range [][]string{s.DNS.Bootstrap, s.DNS.Nameservers} {
		if len(v) == 0 {
			return invalid("dns", "нужны явные IPv4 upstream")
		}
		seen = map[string]bool{}
		for _, a := range v {
			if _, err := DNSAddress(a); err != nil || index == 0 && !ipv4(a) || seen[a] {
				return invalid("dns", "неверный или повторный IPv4 upstream")
			}
			seen[a] = true
		}
	}
	endpoints := map[string]bool{}
	for i, e := range m.Endpoints {
		f := fmt.Sprintf("endpoints[%d]", i)
		if err := identity(e.ID, e.Owner, f, endpoints); err != nil {
			return err
		}
		if e.Type != "vless-reality" || e.Port < 1 || e.Port > 65535 || !idPattern.MatchString(e.CredentialRef) {
			return invalid(f, "нужны vless-reality, порт 1..65535 и credential_ref")
		}
		if !ipv4(e.Server) {
			if _, err := domain(e.Server); err != nil {
				return invalid(f+".server", "ожидался IPv4 или DNS-имя")
			}
		}
	}
	// A transit is a dialer only. It cannot itself have a dialer or be
	// selected as a final exit. Resolve references independent of input order.
	transit := map[string]Endpoint{}
	used := map[string]bool{}
	for _, e := range m.Endpoints {
		if e.TransitOnly {
			if e.Via != "" || !ipv4(e.Server) {
				return invalid("endpoints", "транзиту нужен IPv4 без следующего узла")
			}
			transit[e.ID] = e
		}
	}
	for _, e := range m.Endpoints {
		if e.Via == "" {
			continue
		}
		hop, ok := transit[e.Via]
		if !ok || !ipv4(e.Server) || hop.Server == e.Server && hop.Port == e.Port {
			return invalid("via", "нужен отдельный транзит и числовой IPv4 выхода")
		}
		used[e.Via] = true
	}
	if len(used) != len(transit) {
		return invalid("endpoints", "транзит без выходов")
	}
	groups := map[string]bool{}
	for i, g := range m.Groups {
		f := fmt.Sprintf("groups[%d]", i)
		if e := identity(g.ID, g.Owner, f, groups); e != nil {
			return e
		}
		if err := validateOutlet(g, m); err != nil {
			return err
		}
		if g.OnUnavailable != "block" || !g.Special() && ((g.Mode != "select" && g.Mode != "urltest") || len(g.Members) == 0) {
			return invalid(f, "неверная группа или пустой пул")
		}
		if g.Mode != "urltest" && (g.ProbeURL != "" || g.Interval != nil || g.Timeout != nil) {
			return invalid(f, "probe/interval/timeout поддержаны только для urltest")
		}
		seen = map[string]bool{}
		for _, member := range g.Members {
			if !endpoints[member] || seen[member] || transit[member].TransitOnly {
				return invalid(f+".members", "несуществующий, транзитный или повторный endpoint")
			}
			seen[member] = true
		}
		if g.Mode == "urltest" && !probeURL(g.ProbeURL) || g.ProbeURL != "" && !probeURL(g.ProbeURL) {
			return invalid(f+".probe_url", "нужен HTTP(S) URL без userinfo, query и fragment")
		}
		if g.Interval != nil && (*g.Interval < 30 || *g.Interval > 86400) || g.Timeout != nil && (*g.Timeout < 100 || *g.Timeout > 10000) {
			return invalid(f, "недопустимый interval/timeout")
		}
	}
	lists := map[string]List{}
	seen = map[string]bool{}
	for i, l := range m.Lists {
		f := fmt.Sprintf("lists[%d]", i)
		if e := identity(l.ID, l.Owner, f, seen); e != nil {
			return e
		}
		if !slices.Contains([]string{"domain-suffix", "domain-exact", "domain-regex", "ipv4-cidr"}, l.Kind) || !safeRef(l.PathRef) {
			return invalid(f, "неверный формат или небезопасный path_ref")
		}
		lists[l.ID] = l
	}
	if err := validateSelections(m, lists); err != nil {
		return err
	}
	seen = map[string]bool{}
	for i, r := range m.Rules {
		f := fmt.Sprintf("rules[%d]", i)
		if e := identity(r.ID, r.Owner, f, seen); e != nil {
			return e
		}
		if _, ok := phases[r.Phase]; !ok {
			return invalid(f+".phase", "неизвестная фаза")
		}
		if r.Order == nil || *r.Order < 0 || int64(*r.Order) > 2147483647 {
			return invalid(f+".order", "нужно целое 0..2147483647")
		}
		want := "route"
		if r.Phase == "block" {
			want = "block"
		}
		if r.Phase == "exclusion" {
			want = "direct"
		}
		if r.Action != want || r.Action == "route" && !groups[r.GroupRef] || r.Action != "route" && r.GroupRef != "" {
			return invalid(f, "несовместимые action/phase/group_ref")
		}
		list, has := lists[r.ListRef]
		if r.ListRef != "" && !has {
			return invalid(f+".list_ref", "список не найден")
		}
		if r.ListRef == "" && len(r.SourceCIDRs) == 0 {
			return invalid(f, "пустое условие")
		}
		if r.Phase == "device" && (r.ListRef != "" || len(r.SourceCIDRs) == 0) || (r.Phase == "priority" || r.Phase == "normal") && r.ListRef == "" {
			return invalid(f, "неверные условия для фазы")
		}
		if (r.Phase == "block" || r.Phase == "exclusion") && has && list.Kind == "domain-regex" {
			return invalid(f, "регулярное выражение нельзя использовать в DNS-исключениях")
		}
		if (r.Phase == "block" || r.Phase == "exclusion") && has && list.Kind != "ipv4-cidr" && len(r.SourceCIDRs) > 0 {
			return invalid(f, "source-specific доменные DNS-исключения не поддержаны")
		}
		if e := prefixes(r.SourceCIDRs, f+".source_cidrs"); e != nil {
			return e
		}
		for _, c := range r.SourceCIDRs {
			p, _ := netip.ParsePrefix(c)
			lo, hi := prefixRange(p)
			at := sort.Search(len(coverage), func(i int) bool { return coverage[i].hi >= lo })
			covered := at < len(coverage) && coverage[at].lo <= lo && coverage[at].hi >= hi
			if !covered {
				return invalid(f+".source_cidrs", "источник вне managed_sources")
			}
		}
	}
	return validateDevices(m)
}
func normalize(m Model) Model {
	// Clone before sorting: callers retain their input order and ownership.
	b, _ := json.Marshal(m)
	var detached Model
	_ = json.Unmarshal(b, &detached)
	m = detached
	slices.Sort(m.Settings.SourceInterfaces)
	slices.Sort(m.Settings.ManagedSources)
	slices.SortFunc(m.Settings.Devices, func(a, b DeviceAccess) int { return strings.Compare(a.Source, b.Source) })
	for i := range m.Settings.Devices {
		slices.Sort(m.Settings.Devices[i].Groups)
	}
	slices.Sort(m.Settings.DNS.Bootstrap)
	slices.Sort(m.Settings.DNS.Nameservers)
	for i := range m.Endpoints {
		if !ipv4(m.Endpoints[i].Server) {
			m.Endpoints[i].Server, _ = domain(m.Endpoints[i].Server)
		}
	}
	for i := range m.Groups {
		g := &m.Groups[i]
		if g.Mode != "urltest" {
			continue
		}
		if g.Interval == nil {
			v := 300
			g.Interval = &v
		}
		if g.Timeout == nil {
			v := 3000
			g.Timeout = &v
		}
	}
	slices.SortFunc(m.Endpoints, func(a, b Endpoint) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(m.Groups, func(a, b Group) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(m.Lists, func(a, b List) int { return strings.Compare(a.ID, b.ID) })
	for i := range m.Rules {
		slices.Sort(m.Rules[i].SourceCIDRs)
	}
	// Exact private names can override a wider DIRECT suffix only by explicit
	// consent. Block rules still win. Never escalate an entire suffix or IP list.
	exact := map[string]bool{}
	for _, l := range m.Lists {
		if l.Kind == "domain-exact" {
			exact[l.ID] = true
		}
	}
	elevated := map[string]bool{}
	for _, g := range m.Groups {
		if g.ViVPN != nil && g.ViVPN.OverrideDirect {
			elevated[g.ID] = true
		}
	}
	rank := func(r Rule) int {
		if elevated[r.GroupRef] && r.Phase == "priority" && exact[r.ListRef] {
			return 1
		}
		return phases[r.Phase] * 2
	}
	slices.SortFunc(m.Rules, func(a, b Rule) int {
		if rank(a) != rank(b) {
			return rank(a) - rank(b)
		}
		if *a.Order != *b.Order {
			if *a.Order < *b.Order {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return m
}

type addressRange struct{ lo, hi uint64 }

func prefixRange(p netip.Prefix) (uint64, uint64) {
	a := p.Masked().Addr().As4()
	lo := uint64(binary.BigEndian.Uint32(a[:]))
	return lo, lo + (uint64(1) << (32 - p.Bits())) - 1
}
func managedCoverage(prefixes []string) []addressRange {
	ranges := make([]addressRange, 0, len(prefixes))
	for _, v := range prefixes {
		p, _ := netip.ParsePrefix(v)
		lo, hi := prefixRange(p)
		ranges = append(ranges, addressRange{lo, hi})
	}
	slices.SortFunc(ranges, func(a, b addressRange) int {
		if a.lo < b.lo {
			return -1
		}
		if a.lo > b.lo {
			return 1
		}
		return 0
	})
	merged := []addressRange{}
	for _, r := range ranges {
		if len(merged) == 0 || r.lo > merged[len(merged)-1].hi+1 {
			merged = append(merged, r)
		} else if r.hi > merged[len(merged)-1].hi {
			merged[len(merged)-1].hi = r.hi
		}
	}
	return merged
}

// DecodeObject applies the same strict JSON rules to versioned controller files.
func DecodeObject(data []byte, dst any) error {
	if len(data) > MaxModelBytes {
		return invalid("JSON", "слишком большой файл")
	}
	if e := strictJSON(data, dst); e != nil {
		return invalid("JSON", "неверная структура")
	}
	return nil
}
