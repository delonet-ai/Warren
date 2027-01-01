package lab

import (
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"warren/core/routing"
	"warren/core/state"
)

// Split is the first clean-install profile. Only the summary leaves the CLI.
// The rendered files contain credentials and stay private.
type Split struct {
	settings []routing.GroupSettings
	channels map[string]string // endpoint ID -> first ID on the same resolved channel
	binding  Binding
	files    map[string][]byte
	plan     routing.Plan
	prepared routing.Prepared
	policy   []byte
	sequence uint64
}

func (s *Split) Summary() map[string]any {
	ids := []string{}
	via := map[string]string{}
	for _, ep := range s.plan.Model.Endpoints {
		if ep.TransitOnly {
			continue
		}
		if ep.Via != "" {
			via[ep.ID] = ep.Via
		}
		ids = append(ids, ep.ID)
	}
	groups := []any{}
	for _, g := range s.plan.Model.Groups {
		item := map[string]any{"id": g.ID, "mode": g.Mode, "members": g.Members}
		if g.ViVPN != nil && len(s.binding.Sources) == 1 {
			item["client_allowed"] = slices.Contains(g.ViVPN.Clients, strings.TrimSuffix(s.binding.Sources[0], "/32"))
		}
		for _, v := range s.settings {
			if v.ID == g.ID {
				item["name"] = v.Name
				if v.Geo != nil {
					if len(v.Geo.GeoFilterConfig.Countries) > 0 {
						item["geo"] = v.Geo.GeoFilterConfig
					}
					if v.Geo.Strategy != "" {
						item["failover"] = v.Geo.Strategy
						if pp := v.Geo.PathPolicy; pp != nil {
							item["auto_return"] = pp.AutoReturn
							methods := map[string]string{}
							for _, path := range pp.Paths {
								methods[path.Endpoint] = path.Kind
							}
							item["path_kinds"] = methods
						}
					}
				}
				item["custom"] = v.ID != s.binding.ProbeGroup && v.ID != s.binding.PriorityGroup
			}
		}
		if g.Mode == "urltest" && item["failover"] == nil && g.Interval != nil && g.Timeout != nil {
			item["interval_seconds"], item["timeout_ms"] = *g.Interval, *g.Timeout
		}
		groups = append(groups, item)
	}
	return map[string]any{
		"catalog": routing.Catalog(s.plan.Model), "exits": ids, "via": via, "groups": groups, "priority_group": s.binding.PriorityGroup,
		"candidate_hash": s.plan.CandidateHash, "probe_group": s.binding.ProbeGroup,
		"managed_sources": s.binding.Sources, "interfaces": s.binding.Interfaces,
		"rules": s.plan.Model.Rules, "final_action": s.plan.Model.Settings.FinalAction,
		"lists": s.plan.Snapshots, "dns_listen": s.binding.LANIP + ":1053",
		"engine_build": PatchedEngineVersion, "ready_to_apply": false,
		"block_ipv6_on_source_interfaces": true,
	}
}

func LoadSplit(dir string) (*Split, error) { return loadSplit(dir, nil) }
func loadSplit(dir string, settings []routing.GroupSettings) (*Split, error) {
	for _, part := range []string{"", "credentials", "lists"} {
		if err := privateDir(filepath.Join(dir, part)); err != nil {
			return nil, err
		}
	}
	raw, err := privateFile(filepath.Join(dir, "binding.json"), 65536)
	if err != nil {
		return nil, err
	}
	var b Binding
	if routing.DecodeObject(raw, &b) != nil || b.Installation != "" || b.DeviceIdentity != "" {
		return nil, failure(2, "нужна новая привязка без идентификаторов установки")
	}
	// The real installation ID is generated only by the store.
	b.Installation = strings.Repeat("0", 32)
	if err = b.validate(); err != nil {
		return nil, err
	}
	b.Installation = ""
	raw, err = privateFile(filepath.Join(dir, "routing.json"), routing.MaxModelBytes)
	if err != nil {
		return nil, err
	}
	m, err := routing.Decode(raw)
	if err != nil {
		return nil, err
	}
	p, err := routing.Load(m, filepath.Join(dir, "lists"))
	if err != nil {
		return nil, err
	}
	if len(b.Interfaces) != 1 || len(b.Sources) != 1 || !equalScope(m.Settings.SourceInterfaces, b.Interfaces) || !equalScope(m.Settings.ManagedSources, b.Sources) {
		return nil, failure(2, "для сплита нужен один источник и один вход, совпадающие с привязкой")
	}
	lan := netip.MustParsePrefix(b.LANPrefix)
	source := netip.MustParsePrefix(b.Sources[0])
	if !b.wholeLAN() && (source.Bits() != 32 || !lan.Contains(source.Addr()) || source.Addr().String() == b.LANIP || !source.Addr().IsGlobalUnicast()) {
		return nil, failure(2, "нужен LAN-клиент /32 или точная подсеть br-lan")
	}
	if settings == nil {
		err = validateSplitGroups(m, b)
	} else {
		err = validateManagedScope(m, b)
	}
	if err != nil {
		return nil, err
	}
	for _, ep := range m.Endpoints {
		addr, e := netip.ParseAddr(ep.Server)
		if e != nil || !addr.Is4() || !addr.IsGlobalUnicast() || lan.Contains(addr) {
			return nil, failure(2, "нужен числовой IPv4 сервера вне LAN")
		}
	}
	for _, servers := range [][]string{m.Settings.DNS.Bootstrap, m.Settings.DNS.Nameservers} {
		for _, server := range servers {
			if addr, err := routing.DNSAddress(server); err != nil || addr.String() == b.LANIP || !addr.IsGlobalUnicast() {
				return nil, failure(2, "DNS не должен указывать на сам роутер или loopback")
			}
		}
	}
	creds, err := routing.ReadCredentials(m, filepath.Join(dir, "credentials"))
	if err != nil {
		return nil, err
	}
	// Credential references can be aliases. Resolve them before comparing channels.
	channels, err := resolvedChannels(m, creds)
	if err != nil {
		return nil, err
	}
	if settings != nil {
		policy, e := catalogPolicy(b, settings, channels)
		if e != nil {
			return nil, e
		}
		if err = policy.Validate(m); err != nil {
			return nil, err
		}
	}
	p = p.WithGroupSettings(settings)
	plan, files, err := routing.CompileSplit(p, creds, b.LANIP, b.PriorityGroup, customIDs(b, settings)...)
	if err != nil {
		return nil, err
	}
	for _, list := range plan.Snapshots {
		if list.Count == 0 {
			return nil, failure(2, "пустой список в базовом сплите. Для удаления исключите правило и список из профиля")
		}
	}
	return &Split{binding: b, files: files, plan: plan, prepared: p, channels: channels, settings: settings}, nil
}
func resolvedChannels(m routing.Model, creds map[string]routing.Credential) (map[string]string, error) {
	identities := map[string]string{}
	channels := map[string]string{}
	roles := map[string]string{}
	for _, g := range m.Groups {
		for _, id := range g.Members {
			roles[id] = g.ID
		}
	}
	for _, ep := range m.Endpoints {
		if ep.TransitOnly {
			roles[ep.ID] = "@transit"
		}
		identity := netip.AddrPortFrom(netip.MustParseAddr(ep.Server), uint16(ep.Port)).String() + "/" + creds[ep.CredentialRef].UUID
		if old := identities[identity]; old != "" && roles[old] != roles[ep.ID] && (roles[old] == "@transit" || roles[ep.ID] == "@transit" || roles[old] != "" && roles[ep.ID] != "") {
			return nil, failure(2, "один канал используется в разных ролях")
		}
		if identities[identity] == "" {
			identities[identity] = ep.ID
		}
		channels[ep.ID] = identities[identity]
	}
	return channels, nil
}

func (s *Split) stage(store *state.Store, engine string, rev uint64) (state.Generation, error) {
	return s.stageWithCheckpoint(store, engine, rev, nil)
}
func (s *Split) stageWithCheckpoint(store *state.Store, engine string, rev uint64, checkpoint func(string) error) (state.Generation, error) {
	tmp, err := os.MkdirTemp("", "warren-split-")
	if err != nil {
		return state.Generation{}, err
	}
	defer os.RemoveAll(tmp)
	bundle := filepath.Join(tmp, "engine")
	if err = routing.WriteBundle(bundle, s.files); err != nil {
		return state.Generation{}, err
	}
	return store.Stage(state.Input{BeforePublish: checkpoint, ExitPolicy: s.policy, ExpectedSequence: s.sequence, Bundle: bundle, Engine: engine, EngineSHA256: PatchedEngineSHA256, EngineBuild: PatchedEngineVersion, ExpectedRevision: rev})
}

// A profile update may not silently change ownership, scope or allowed exits.
func (s *Split) Stage(expected uint64) (state.Generation, error) {
	store, p, err := OpenPersistent(PersistentRoot)
	if err != nil {
		return state.Generation{}, err
	}
	snap, err := store.Status()
	if err != nil {
		return state.Generation{}, err
	}
	id := snap.Record.Active
	if id == "" {
		id = snap.Record.Desired
	}
	p, err = p.forGeneration(id)
	if err != nil {
		return state.Generation{}, err
	}
	if len(p.settings) > 0 {
		return state.Generation{}, failure(3, "каталогом выходов управляет редактор LuCI")
	}
	if len(p.feeds) > 0 {
		return state.Generation{}, failure(3, "Профиль содержит подписки. Внесите изменения в LuCI")
	}
	b := p.binding
	if b.DeviceIdentity == "" {
		return state.Generation{}, failure(3, "нет привязки к плате")
	}
	b.DeviceIdentity, b.Installation = "", ""
	// The single-IP and one-element array forms have identical semantics.
	candidate := s.binding
	candidate.ExpectedIPv4s, err = candidate.expectedExits()
	if err != nil {
		return state.Generation{}, err
	}
	b.ExpectedIPv4s, err = b.expectedExits()
	if err != nil {
		return state.Generation{}, err
	}
	candidate.ExpectedIPv4, b.ExpectedIPv4 = "", ""
	if !reflect.DeepEqual(candidate, b) {
		return state.Generation{}, failure(3, "изменение привязки требует отдельной операции")
	}
	return s.stage(store, filepath.Join(p.root, "objects", PatchedEngineSHA256, "mihomo"), expected)
}

func (s *Split) Install(engine string) (state.Generation, error) {
	var zero state.Generation
	uplink, err := setupUplink()
	if err != nil {
		return zero, err
	}
	if s.binding.WANInterface != uplink {
		return zero, failure(2, "Профиль не соответствует порту WAN платы")
	}
	if err = inspectNative(s.binding.spec()); err != nil {
		return zero, err
	}
	identity, err := hardwareIdentity(hardwareSerial)
	if err != nil {
		return zero, err
	}
	return s.initialize(PersistentRoot, engine, identity, func(b Binding, root string, v state.View) error {
		spec := b.spec()
		spec.Mode = "isolated-w3-runtime"
		p := &PersistentBackend{binding: b, root: root, work: filepath.Join(runtimeHome, b.Installation),
			c: &Controller{runner: Native{}, spec: spec}}
		if err := p.Check(v); err != nil {
			return err
		}
		rule, route, err := p.kernelInventory()
		if err != nil {
			return err
		}
		owned, err := p.c.owned()
		if err != nil {
			return err
		}
		if rule || route || owned {
			return failure(3, "ресурсы маршрутизации уже заняты")
		}
		return nil
	})
}

// Prepare the entire disabled store on the target filesystem before publishing.
// No route, service, boot hook or global configuration is activated here.
func (s *Split) initialize(root, engine, identity string, check func(Binding, string, state.View) error) (state.Generation, error) {
	var zero state.Generation
	parent := filepath.Dir(root)
	if err := privateDir(parent); err != nil {
		return zero, err
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		return zero, failure(3, "хранилище уже существует")
	}
	dir, err := os.MkdirTemp(parent, ".split-")
	if err != nil {
		return zero, err
	}
	defer os.RemoveAll(dir)
	tempRoot := filepath.Join(dir, "store")
	store, err := state.Init(tempRoot)
	if err != nil {
		return zero, err
	}
	gen, err := s.stage(store, engine, 0)
	if err != nil {
		return zero, err
	}
	if err = store.Verify(gen.ID); err != nil {
		return zero, err
	}
	snap, err := store.Status()
	if err != nil {
		return zero, err
	}
	b := s.binding
	b.Installation, b.DeviceIdentity = snap.Record.Installation, identity
	if err = b.validate(); err != nil {
		return zero, err
	}
	if err = atomicPrivate(filepath.Join(tempRoot, "platform.json"), pretty(b)); err != nil {
		return zero, err
	}
	view := state.View{Generation: gen, EnginePath: filepath.Join(tempRoot, "objects", gen.EngineSHA256, "mihomo"),
		EngineHome: filepath.Join(tempRoot, "generations", gen.ID, "engine"), CacheRoot: filepath.Join(tempRoot, "cache")}
	if err = check(b, tempRoot, view); err != nil {
		return zero, err
	}
	// Complete the one-time marker and database together before the first
	// activation. An interrupted initialization cannot strand a published
	// identity without its sole DB, or reset the cache of an existing store.
	p := &PersistentBackend{binding: b, root: tempRoot, c: &Controller{runner: Native{}}}
	if err = p.prepareCache(view); err != nil {
		return zero, err
	}
	if err = syncDirectory(view.CacheRoot); err != nil {
		return zero, err
	}
	if err = os.Rename(tempRoot, root); err != nil {
		return zero, err
	}
	if err = syncDirectory(parent); err != nil {
		return zero, failure(5, "хранилище опубликовано, нужна проверка после ошибки записи")
	}
	return gen, nil
}

// Keep policy data independent of provider names.
func validateSplitGroups(m routing.Model, b Binding) error {
	roles := map[string]string{}
	var main, priority bool
	for _, g := range m.Groups {
		if g.ID != b.ProbeGroup && (b.PriorityGroup == "" || g.ID != b.PriorityGroup) {
			return failure(2, "группа вне привязки")
		}
		for _, id := range g.Members {
			if roles[id] != "" {
				return failure(2, "выход состоит в обеих группах")
			}
			roles[id] = g.ID
		}
	}
	for _, ep := range m.Endpoints {
		if ep.TransitOnly {
			roles[ep.ID] = "@transit"
		}
	}
	if len(roles) != len(m.Endpoints) {
		return failure(2, "выход без группы")
	}
	type key struct {
		server, ref string
		port        int
	}
	seen := map[key]string{}
	for _, ep := range m.Endpoints {
		k := key{ep.Server, ep.CredentialRef, ep.Port}
		if seen[k] != "" && seen[k] != roles[ep.ID] {
			return failure(2, "один канал под разными именами")
		}
		seen[k] = roles[ep.ID]
	}
	for _, r := range m.Rules {
		switch r.Phase {
		case "normal", "device":
			if r.GroupRef != b.ProbeGroup {
				return failure(2, "общий маршрут указывает другую группу")
			}
			if r.Phase == "device" && !slices.Equal(r.SourceCIDRs, b.Sources) {
				return failure(2, "неверная область полного туннеля")
			}
			main = true
		case "priority":
			if b.PriorityGroup == "" || r.GroupRef != b.PriorityGroup {
				return failure(2, "нужен отдельный выход для приоритетного списка")
			}
			priority = true
		}
	}
	if !main || priority != (b.PriorityGroup != "") {
		return failure(2, "нужны правила для всех настроенных групп")
	}
	return nil
}
