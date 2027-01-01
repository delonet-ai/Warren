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

func GateName(id, priority string) string {
	if id == priority {
		return PriorityGate
	}
	return "warren-group-" + id
}

func engineRule(r Rule, gate string) string {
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
	if gate != "" && r.Action == "route" {
		target = gate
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
func CompileSplit(p Prepared, credentials map[string]Credential, lanIP, priority string, extra ...string) (Plan, map[string][]byte, error) {
	if priority == "" && len(extra) == 0 {
		return CompileLab(p, credentials, lanIP)
	}
	address, err := netip.ParseAddr(lanIP)
	if err != nil || !address.Is4() || !address.IsGlobalUnicast() {
		return Plan{}, nil, invalid("split DNS", "нужен LAN IPv4")
	}
	return renderEngine(p, credentials, nil, lanIP, true, "", priority, true, extra...)
}

func compileEngine(p Prepared, credentials map[string]Credential, previous *Plan, dnsIP string, persistFakeIP bool, bootstrapGroup, priority string) (Plan, map[string][]byte, error) {
	return renderEngine(p, credentials, previous, dnsIP, persistFakeIP, bootstrapGroup, priority, true)
}

func renderEngine(p Prepared, credentials map[string]Credential, previous *Plan, dnsIP string, persistFakeIP bool, bootstrapGroup, priority string, cachedNames bool, extra ...string) (Plan, map[string][]byte, error) {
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
	// Different clients may apply different actions to the same domain.
	// Keep the name on every path rather than publishing a global real-IP exception.
	if len(p.model.Settings.Devices) > 0 {
		filters = []string{}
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
	var vpnID string
	var vpn *ViVPNPolicy
	follows := map[string]bool{}
	groups := []any{}
	for _, g := range p.model.Groups {
		members := []string{}
		// The supervisor chooses only verified endpoints. Native URLTest must
		// never move a protected connection to an unverified path.
		if geo := p.geo[g.ID]; geo != nil {
			g.Members = geo.Candidates
			g.Mode = "select"
		}
		for _, id := range g.Members {
			members = append(members, endpointName(id))
		}
		switch g.Mode {
		case "follow":
			parent := groupName("general")
			if slices.Contains(extra, "general") {
				parent = GateName("general", priority)
			}
			if priority == "general" || priority == g.ID || slices.Contains(extra, g.ID) {
				return Plan{}, nil, invalid("follow", "неверная привязка общего пула")
			}
			members = []string{parent}
			follows[g.ID] = true
		case "vivpn":
			if !slices.Contains(extra, g.ID) || priority == g.ID {
				return Plan{}, nil, invalid("vivpn", "нужна защита группы")
			}
			vpnID, vpn = g.ID, g.ViVPN
			proxies = append(proxies, object("name", vpnProxy, "type", "direct", "interface-name", "vivpn0", "ip-version", "ipv4"))
			members = []string{vpnProxy}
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
	protected := map[string]string{}
	ids := extra
	if priority != "" {
		ids = append([]string{priority}, extra...)
	}
	for _, id := range ids {
		if protected[id] != "" || !slices.ContainsFunc(p.model.Groups, func(g Group) bool { return g.ID == id }) {
			return Plan{}, nil, invalid("priority", "группа отсутствует или повторяется")
		}
		protected[id] = GateName(id, priority)
		groups = append(groups, object("name", protected[id], "type", "select", "proxies", []string{"REJECT", groupName(id)}))
	}
	for id := range follows {
		protected[id] = groupName(id)
	}
	dnsPolicy := map[string]any{}
	var privateNames []string
	rules, deviceErr := deviceEngineRules(p.model, protected)
	if deviceErr != nil {
		return Plan{}, nil, deviceErr
	}
	for _, r := range p.model.Rules {
		policy := p.geo[r.GroupRef]
		managedMain := policy != nil && policy.Main
		if managedMain && (protected[r.GroupRef] == "" || (r.Phase != "normal" && r.Phase != "device" && r.Phase != "override")) {
			return Plan{}, nil, invalid("failover", "нет защиты общего пула")
		}
		if len(protected) > 0 && r.Phase != "override" && (r.Phase == "priority" || managedMain) != (protected[r.GroupRef] != "") {
			return Plan{}, nil, invalid("priority", "правило указывает другую группу")
		}
		if vpn != nil && r.GroupRef == vpnID {
			list := p.snapshots[r.ListRef]
			if len(r.SourceCIDRs) != 0 || r.ListRef == "" || list.Kind == "domain-regex" {
				return Plan{}, nil, invalid("vivpn", "нужен список доменов или корпоративных IPv4 без иных ограничений источника")
			}
			if list.Kind == "ipv4-cidr" {
				for _, addr := range list.Entries {
					cidr, e := netip.ParsePrefix(addr)
					if e != nil || !privateDNS(cidr.Addr().String()) || cidr.Bits() < 16 {
						return Plan{}, nil, invalid("vivpn", "нужна сеть Cisco 10.x с маской от /16")
					}
				}
			} else {
				if vpn.OverrideDirect && r.Phase == "priority" && list.Kind == "domain-exact" {
					privateNames = append(privateNames, "RULE-SET,"+listName(r.ListRef)+",fake-ip")
				}
				dnsPolicy["rule-set:"+listName(r.ListRef)] = []string{"udp://" + vpn.DNS + ":53#" + protected[vpnID]}
			}
			deny := r
			deny.Action = "block"
			for _, ip := range vpn.Clients {
				r.SourceCIDRs = append(r.SourceCIDRs, ip+"/32")
			}
			rules = append(rules, engineRule(r, protected[vpnID]), engineRule(deny, ""))
			continue
		}
		rules = append(rules, engineRule(r, protected[r.GroupRef]))
	}
	rules = append(rules, "MATCH,DIRECT")
	cfg := object("mode", "rule", "log-level", "warning", "ipv6", false, "allow-lan", false, "bind-address", "127.0.0.1", "find-process-mode", "off", "tproxy-port", 1536, "external-controller-unix", "run/controller.sock", "profile", object("store-selected", false, "store-fake-ip", persistFakeIP), "sniffer", object("enable", false), "geo-auto-update", false,
		"dns", object("enable", true, "listen", netip.AddrPortFrom(netip.MustParseAddr(dnsIP), 1053).String(), "ipv6", false, "enhanced-mode", "fake-ip", "fake-ip-range", "198.18.0.1/16", "fake-ip-filter", filters, "default-nameserver", p.model.Settings.DNS.Bootstrap, "proxy-server-nameserver", p.model.Settings.DNS.Bootstrap, "nameserver", p.model.Settings.DNS.Nameservers), "proxies", proxies, "proxy-groups", groups, "rule-providers", providers, "rules", rules)
	if len(dnsPolicy) > 0 {
		cfg["dns"].(map[string]any)["nameserver-policy"] = dnsPolicy
	}
	if len(privateNames) > 0 && len(filters) > 0 {
		// A real IP from the parent exclusion would lose the original hostname
		// before TPROXY. Mirror the same narrow precedence in the DNS filter.
		dns := cfg["dns"].(map[string]any)
		for _, l := range p.model.Lists {
			if excluded[l.ID] && (l.Kind == "domain-suffix" || l.Kind == "domain-exact") {
				privateNames = append(privateNames, "RULE-SET,"+listName(l.ID)+",real-ip")
			}
		}
		dns["fake-ip-filter-mode"] = "rule"
		dns["fake-ip-filter"] = append(privateNames, "MATCH,fake-ip")
	}
	// A device rule also captures connections to real addresses cached before
	// activation. Only use a visible name for this flow, never as an IP grant.
	if cachedNames && (len(p.model.Settings.Devices) > 0 || len(filters) != 0 && slices.ContainsFunc(p.model.Rules, func(r Rule) bool { return r.Phase == "device" })) {
		skip := []string{"198.18.0.0/16"}
		for _, l := range p.model.Lists {
			if l.Kind == "ipv4-cidr" {
				skip = append(skip, "rule-set:"+listName(l.ID))
			}
		}
		cfg["sniffer"] = object("enable", true, "parse-pure-ip", true,
			"force-dns-mapping", false, "override-destination", false,
			"skip-dst-address", skip, "sniff", object(
				"TLS", object("ports", []string{"443"}),
				"QUIC", object("ports", []string{"443"})))
	}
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
const FirstCustomProbe = 1539

func ProbeListeners(general, priority string, extra ...string) []byte {
	return ManagedListeners(general, priority, nil, extra...)
}
func ManagedListeners(general, priority string, settings []GroupSettings, extra ...string) []byte {
	return runtimeListeners(false, general, priority, settings, extra...)
}
func AWGListeners(general, priority string, settings []GroupSettings, extra ...string) []byte {
	return runtimeListeners(true, general, priority, settings, extra...)
}
func runtimeListeners(awg bool, general, priority string, settings []GroupSettings, extra ...string) []byte {
	listener := func(name, group string, port int) any {
		return object("name", name, "type", "http", "listen", "127.0.0.1", "port", port, "proxy", groupName(group))
	}
	listeners := []any{listener("w3-check", general, 1537)}
	if priority != "" {
		listeners = append(listeners, listener("priority-check", priority, 1538))
	}
	for i, id := range extra {
		if slices.ContainsFunc(settings, func(g GroupSettings) bool { return g.ID == id && g.ViVPN != nil }) {
			continue
		}
		listeners = append(listeners, listener("check-"+id, id, FirstCustomProbe+i))
	}
	ports := GeoPorts(settings)
	controls := map[string]bool{}
	for _, v := range settings {
		if v.Geo != nil && v.Geo.Strategy != "" {
			for _, id := range v.Geo.Candidates {
				controls[id] = true
			}
		}
	}
	var ids []string
	for id := range ports {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if controls[id] {
			listeners = append(listeners, object("name", "control-"+id, "type", "tunnel", "listen", "127.0.0.1", "port", ControlPort(ports[id]), "network", []string{"tcp"}, "target", "8.8.8.8:443", "proxy", endpointName(id)))
		}
		for i, network := range []string{"tcp", "udp"} {
			target := "1.1.1.1:443"
			if i == 1 {
				target = "1.1.1.1:53"
			}
			listeners = append(listeners, object("name", "geo-"+network+"-"+id, "type", "tunnel", "listen", "127.0.0.1", "port", ports[id]+i, "network", []string{network}, "target", target, "proxy", endpointName(id)))
		}
	}
	if awg {
		listeners = append(listeners, awgListeners()...)
	}
	return yamlBytes(object("listeners", listeners))
}
