package routing

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

type PlatformPlan struct {
	Strategy            string   `json:"strategy"`
	SourceInterfaces    []string `json:"source_interfaces"`
	ManagedSources      []string `json:"managed_sources"`
	Protocols           []string `json:"protocols"`
	BlockIPv6Interfaces []string `json:"block_ipv6_interfaces"`
	DNSForward          string   `json:"dnsmasq_upstream"`
	Guard               string   `json:"guard"`
	DisableOffload      bool     `json:"disable_flow_offload"`
	RequiresInventory   bool     `json:"requires_platform_inventory"`
	Unresolved          []string `json:"unresolved"`
}
type Plan struct {
	APIVersion        int          `json:"api_version"`
	Mode              string       `json:"mode"`
	ReadyToApply      bool         `json:"ready_to_apply"`
	CandidateHash     string       `json:"candidate_hash"`
	ExpectedRevision  *uint64      `json:"expected_revision"`
	CompilerVersion   string       `json:"compiler_version"`
	EngineVersion     string       `json:"engine_version"`
	CredentialBinding string       `json:"credential_revision_binding"`
	Model             Model        `json:"model"`
	Snapshots         []Snapshot   `json:"snapshots"`
	Platform          PlatformPlan `json:"platform"`
	Changes           []Change     `json:"changes"`
}
type Change struct {
	Object string `json:"object"`
	Kind   string `json:"kind"`
}

func platform(s Settings) PlatformPlan {
	return PlatformPlan{
		Strategy: "full-managed-tproxy", SourceInterfaces: s.SourceInterfaces, ManagedSources: s.ManagedSources,
		Protocols: []string{"tcp", "udp"}, BlockIPv6Interfaces: s.SourceInterfaces, DNSForward: "127.0.0.1#1053",
		Guard: "hold-until-platform-reconcile", DisableOffload: true, RequiresInventory: true,
		Unresolved: []string{"локальные адреса и LAN-исключения", "fw4/kernel и безопасная ранняя загрузка", "свободные fwmark, routing table и rule priority", "текущее владение DNS/firewall/offload", "LAN-путь, post-check и восстановление"},
	}
}
func ModelHash(m Model) string { return hash(jsonBytes(normalize(m))) }
func publicPlan(p Prepared) Plan {
	ss := make([]Snapshot, 0, len(p.model.Lists))
	for _, l := range p.model.Lists {
		s := p.snapshots[l.ID]
		ss = append(ss, Snapshot{ID: s.ID, Kind: s.Kind, SHA256: s.SHA256, Count: s.Count})
	}
	out := Plan{APIVersion: 1, Mode: "offline", ReadyToApply: false, CompilerVersion: CompilerVersion, EngineVersion: EngineVersion, CredentialBinding: "unavailable-offline", Model: p.model, Snapshots: ss, Platform: platform(p.model.Settings)}
	// Public hashes never incorporate credential values or secret-dependent hashes.
	out.CandidateHash = hash(jsonBytes(struct {
		Model            Model
		Snapshots        []Snapshot
		Platform         PlatformPlan
		Compiler, Engine string
	}{out.Model, ss, out.Platform, CompilerVersion, EngineVersion}))
	return out
}
func snapshotData(s Snapshot) []byte {
	var b strings.Builder
	for _, v := range s.Entries {
		if s.Kind == "domain-suffix" {
			b.WriteString("+.")
		} else if s.Kind == "domain-regex" {
			b.WriteString("DOMAIN-REGEX,")
		}
		b.WriteString(v)
		b.WriteByte('\n')
	}
	return []byte(b.String())
}
func object(kv ...any) map[string]any {
	out := map[string]any{}
	for i := 0; i < len(kv); i += 2 {
		out[kv[i].(string)] = kv[i+1]
	}
	return out
}
func endpointName(s string) string { return "ep-" + s }
func groupName(s string) string    { return "grp-" + s }
func listName(s string) string     { return "lst-" + s }
func destination(r Rule) string {
	switch r.Action {
	case "block":
		return "REJECT"
	case "direct":
		return "DIRECT"
	default:
		return groupName(r.GroupRef)
	}
}

const PriorityGate = "warren-priority"

func engineRule(r Rule, gate bool) string {
	src := make([]string, 0, len(r.SourceCIDRs))
	for _, v := range r.SourceCIDRs {
		src = append(src, "SRC-IP-CIDR,"+v)
	}
	var source string
	if len(src) == 1 {
		source = src[0]
	} else if len(src) > 1 {
		source = "OR,((" + strings.Join(src, "),(") + "))"
	}
	target := destination(r)
	if gate && r.Phase == "priority" {
		target = PriorityGate
	}
	var dest string
	if r.ListRef != "" {
		dest = "RULE-SET," + listName(r.ListRef)
	}
	if source != "" && dest != "" {
		return "AND,((" + source + "),(" + dest + "))," + target
	}
	if source != "" {
		return source + "," + target
	}
	return dest + "," + target
}

// Compile returns a private, self-contained staging bundle. It does not run an
// engine or create host files. Only Plan is safe to include in CLI/API output.
func Compile(p Prepared, credentials map[string]Credential, previous *Plan) (Plan, map[string][]byte, error) {
	return compileEngine(p, credentials, previous, "127.0.0.1", false, "", "")
}

// CompileLab renders DNS on a concrete LAN address for scoped nft DNAT. The
// resulting bundle remains a proposal; only the isolated lab controller applies it.
func CompileLab(p Prepared, credentials map[string]Credential, lanIP string) (Plan, map[string][]byte, error) {
	return CompileLabBootstrap(p, credentials, lanIP, "")
}

// CompileLabBootstrap optionally provides a loopback-only HTTP proxy fixed to a
// validated group, before LAN interception and before remote lists are fetched.
func CompileLabBootstrap(p Prepared, credentials map[string]Credential, lanIP, bootstrapGroup string) (Plan, map[string][]byte, error) {
	if bootstrapGroup != "" {
		found := false
		for _, g := range p.model.Groups {
			if g.ID == bootstrapGroup {
				found = true
			}
		}
		if !found {
			return Plan{}, nil, invalid("lab bootstrap", "неизвестная группа")
		}
	}
	address, e := netip.ParseAddr(lanIP)
	if e != nil || !address.Is4() || address.IsUnspecified() || address.IsLoopback() {
		return Plan{}, nil, invalid("lab DNS", "нужен конкретный LAN IPv4")
	}
	return compileEngine(p, credentials, nil, address.String(), true, bootstrapGroup, "")
}

// CompileSplit starts the priority selector on REJECT. Only the runtime
// may open it after checking the separate group's egress.
func CompileSplit(p Prepared, credentials map[string]Credential, lanIP, priority string) (Plan, map[string][]byte, error) {
	if priority == "" {
		return CompileLab(p, credentials, lanIP)
	}
	address, err := netip.ParseAddr(lanIP)
	if err != nil || !address.Is4() || !address.IsGlobalUnicast() {
		return Plan{}, nil, invalid("split DNS", "нужен LAN IPv4")
	}
	return compileEngine(p, credentials, nil, lanIP, true, "", priority)
}

func compileEngine(p Prepared, credentials map[string]Credential, previous *Plan, dnsIP string, persistFakeIP bool, bootstrapGroup, priority string) (Plan, map[string][]byte, error) {
	if e := Validate(p.model); e != nil {
		return Plan{}, nil, e
	}
	p.model = normalize(p.model)
	files := map[string][]byte{}
	providers := map[string]any{}
	filters := []string{}
	excluded := map[string]bool{}
	providerBytes := 0
	for _, r := range p.model.Rules {
		if r.Phase == "exclusion" && r.ListRef != "" {
			excluded[r.ListRef] = true
		}
	}
	for _, l := range p.model.Lists {
		s, ok := p.snapshots[l.ID]
		if !ok || s.Kind != l.Kind || s.ID != l.ID || s.Count != len(s.Entries) {
			return Plan{}, nil, invalid("snapshots", "модель не подготовлена загрузчиком")
		}
		if e := validateSnapshot(s); e != nil {
			return Plan{}, nil, e
		}
		name := "lists/" + listName(l.ID) + ".txt"
		files[name] = snapshotData(s)
		providerBytes += len(files[name])
		if len(files[name]) > MaxListBytes || providerBytes > MaxTotalListBytes {
			return Plan{}, nil, invalid("snapshots", "превышен бюджет сгенерированных providers")
		}
		behavior := "domain"
		if l.Kind == "ipv4-cidr" {
			behavior = "ipcidr"
		} else if l.Kind == "domain-regex" {
			behavior = "classical"
		}
		providers[listName(l.ID)] = object("type", "file", "behavior", behavior, "format", "text", "path", "./"+name)
		if excluded[l.ID] && l.Kind == "domain-exact" {
			filters = append(filters, s.Entries...)
		}
		if excluded[l.ID] && l.Kind == "domain-suffix" {
			for _, d := range s.Entries {
				filters = append(filters, "+."+d)
			}
		}
	}
	slices.Sort(filters)
	filters = slices.Compact(filters)
	proxies := []any{}
	for _, ep := range p.model.Endpoints {
		c, ok := credentials[ep.CredentialRef]
		if !ok || validateCredential(c) != nil {
			return Plan{}, nil, invalid("credential "+ep.CredentialRef, "нужен проверенный набор VLESS Reality")
		}
		proxy := object("name", endpointName(ep.ID), "type", "vless", "server", ep.Server, "port", ep.Port, "uuid", strings.ToLower(c.UUID), "tls", true, "udp", true, "servername", strings.TrimSuffix(strings.ToLower(c.ServerName), "."), "client-fingerprint", c.Fingerprint, "flow", c.Flow, "packet-encoding", c.PacketEncoding, "reality-opts", object("public-key", c.PublicKey, "short-id", strings.ToLower(*c.ShortID)))
		if ep.Via != "" {
			proxy["dialer-proxy"] = endpointName(ep.Via)
		}
		if c.Flow == "none" {
			delete(proxy, "flow")
		}
		proxies = append(proxies, proxy)
	}
	groups := []any{}
	for _, g := range p.model.Groups {
		members := []string{}
		for _, id := range g.Members {
			members = append(members, endpointName(id))
		}
		typ := "select"
		if g.Mode == "urltest" {
			typ = "url-test"
		}
		item := object("name", groupName(g.ID), "type", typ, "proxies", members, "empty-fallback", "REJECT")
		if g.Mode == "urltest" {
			item["url"] = g.ProbeURL
			item["interval"] = *g.Interval
			item["timeout"] = *g.Timeout
			item["lazy"] = false
		}
		groups = append(groups, item)
	}
	if priority != "" {
		if !slices.ContainsFunc(p.model.Groups, func(g Group) bool { return g.ID == priority }) {
			return Plan{}, nil, invalid("priority", "группа отсутствует")
		}
		groups = append(groups, object("name", PriorityGate, "type", "select", "proxies", []string{"REJECT", groupName(priority)}))
	}
	rules := []string{}
	for _, r := range p.model.Rules {
		if priority != "" && r.Phase == "priority" && r.GroupRef != priority {
			return Plan{}, nil, invalid("priority", "правило указывает другую группу")
		}
		rules = append(rules, engineRule(r, priority != ""))
	}
	rules = append(rules, "MATCH,DIRECT")
	cfg := object("mode", "rule", "log-level", "warning", "ipv6", false, "allow-lan", false, "bind-address", "127.0.0.1", "find-process-mode", "off", "tproxy-port", 1536, "external-controller-unix", "run/controller.sock", "profile", object("store-selected", false, "store-fake-ip", persistFakeIP), "sniffer", object("enable", false), "geo-auto-update", false,
		"dns", object("enable", true, "listen", netip.AddrPortFrom(netip.MustParseAddr(dnsIP), 1053).String(), "ipv6", false, "enhanced-mode", "fake-ip", "fake-ip-range", "198.18.0.1/16", "fake-ip-filter", filters, "default-nameserver", p.model.Settings.DNS.Bootstrap, "proxy-server-nameserver", p.model.Settings.DNS.Bootstrap, "nameserver", p.model.Settings.DNS.Nameservers), "proxies", proxies, "proxy-groups", groups, "rule-providers", providers, "rules", rules)
	if bootstrapGroup != "" {
		cfg["listeners"] = []any{object("name", "w2-bootstrap", "type", "http", "listen", "127.0.0.1", "port", 1537, "proxy", groupName(bootstrapGroup))}
	}
	files["mihomo.yaml"] = yamlBytes(cfg)
	plan := publicPlan(p)
	plan.Changes = Diff(previous, plan)
	files["model.json"] = pretty(plan.Model)
	files["plan.json"] = pretty(plan)
	// Private artifact digests include credential material. Never print this
	// manifest, its digest, or a digest derived from it in public plan/status.
	digests := map[string]string{}
	for name, b := range files {
		digests[name] = hash(b)
	}
	files["manifest.json"] = pretty(object("manifest_version", 1, "mode", "offline", "ready_to_apply", false, "candidate_hash", plan.CandidateHash, "compiler_version", CompilerVersion, "engine_version", EngineVersion, "artifact_sha256", digests))
	files["run/.keep"] = []byte{}
	return plan, files, nil
}

func validateSnapshot(s Snapshot) error {
	for i, v := range s.Entries {
		if i > 0 && s.Entries[i-1] >= v {
			return invalid("snapshot "+s.ID, "нарушен порядок/уникальность")
		}
		if value, err := NormalizeEntry(s.Kind, v); err != nil || value != v {
			return invalid("snapshot "+s.ID, "неверная запись")
		}
	}
	if s.SHA256 != hash(jsonBytes(struct {
		Kind    string
		Entries []string
	}{s.Kind, s.Entries})) {
		return invalid("snapshot "+s.ID, "digest не соответствует данным")
	}
	return nil
}
func pretty(v any) []byte { b, _ := json.MarshalIndent(v, "", "  "); return append(b, '\n') }

// Emit only the JSON-compatible subset of YAML: all string keys and values are
// quoted, map order is fixed, aliases/tags/raw interpolation are impossible.
func yamlBytes(v any) []byte {
	var b bytes.Buffer
	var emit func(any, int)
	scalar := func(v any) string {
		switch x := v.(type) {
		case string:
			return strconv.Quote(x)
		case bool:
			if x {
				return "true"
			}
			return "false"
		case int:
			return strconv.Itoa(x)
		default:
			panic(fmt.Sprintf("unsupported YAML scalar %T", v))
		}
	}
	empty := func(v any) (string, bool) {
		switch x := v.(type) {
		case map[string]any:
			if len(x) == 0 {
				return "{}", true
			}
			return "", false
		case []any:
			if len(x) == 0 {
				return "[]", true
			}
			return "", false
		case []string:
			if len(x) == 0 {
				return "[]", true
			}
			return "", false
		default:
			return scalar(v), true
		}
	}
	emit = func(v any, n int) {
		indent := strings.Repeat(" ", n)
		switch x := v.(type) {
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				b.WriteString(indent + strconv.Quote(k) + ":")
				if s, ok := empty(x[k]); ok {
					b.WriteString(" " + s + "\n")
				} else {
					b.WriteByte('\n')
					emit(x[k], n+2)
				}
			}
		case []any:
			for _, v := range x {
				b.WriteString(indent + "-")
				if s, ok := empty(v); ok {
					b.WriteString(" " + s + "\n")
				} else {
					b.WriteByte('\n')
					emit(v, n+2)
				}
			}
		case []string:
			for _, s := range x {
				b.WriteString(indent + "- " + strconv.Quote(s) + "\n")
			}
		default:
			panic("unsupported YAML container")
		}
	}
	emit(v, 0)
	return b.Bytes()
}

// ProbeListeners renders the runtime-only checks. Routing through the underlying
// group lets us validate it without opening the selector to clients.
func ProbeListeners(general, priority string) []byte {
	listener := func(name, group string, port int) any {
		return object("name", name, "type", "http", "listen", "127.0.0.1", "port", port, "proxy", groupName(group))
	}
	listeners := []any{listener("w3-check", general, 1537)}
	if priority != "" {
		listeners = append(listeners, listener("priority-check", priority, 1538))
	}
	return yamlBytes(object("listeners", listeners))
}
