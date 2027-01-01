package lab

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"warren/core/routing"
	"warren/core/state"
)

const SetupEngine = "/etc/warren/setup/mihomo"
const maxPageBytes = 6000

type PanelChange struct {
	Single    *singlePoint          `json:"single_point,omitempty"`
	Device    *routing.DeviceAccess `json:"device,omitempty"`
	Selection *listSelection        `json:"selection,omitempty"`
	RuleOrder []string              `json:"rule_order,omitempty"`
	Routing   *routing.GroupChanges `json:"routing,omitempty"`
	Feed      *feedAction           `json:"feed,omitempty"`
	Sequence  uint64                `json:"sequence"`
	Client    string                `json:"client,omitempty"`
	DNS       string                `json:"dns,omitempty"`
	Upstream  string                `json:"upstream,omitempty"`
	Lists     []PanelList           `json:"lists,omitempty"`
	Exits     []PanelExit           `json:"exits,omitempty"`
	Groups    []PanelGroup          `json:"groups,omitempty"`
	Full      *bool                 `json:"full,omitempty"`
}
type PanelList struct {
	ID        string `json:"id"`
	Kind      string `json:"kind,omitempty"`
	Phase     string `json:"phase,omitempty"`
	Operation string `json:"op"`
	Text      string `json:"text,omitempty"`
}
type PanelExit struct {
	ID     string `json:"id"`
	Server string `json:"server,omitempty"`
	Group  string `json:"group,omitempty"`
	Link   string `json:"link,omitempty"`
	Via    string `json:"via,omitempty"`
	Remove bool   `json:"remove,omitempty"`
}
type PanelGroup struct {
	Group    string   `json:"group"`
	Mode     string   `json:"mode"`
	Member   string   `json:"member,omitempty"`
	Interval *int     `json:"interval_seconds,omitempty"`
	Timeout  *int     `json:"timeout_ms,omitempty"`
	Allowed  []string `json:"allowed,omitempty"`
}
type editor struct {
	baseline routing.Prepared
	settings []routing.GroupSettings
	model    routing.Model
	binding  Binding
	creds    map[string]routing.Credential
	contents map[string][]string
	feeds    []subscription
}

func panelError(msg string) error { return failure(2, msg) }
func setupBinding() (Binding, error) {
	var b Binding
	if _, e := os.Lstat(PersistentRoot); !os.IsNotExist(e) {
		return b, panelError("Хранилище уже создано")
	}
	if privateDir(filepath.Dir(SetupEngine)) != nil {
		return b, panelError("Сначала установите мастер")
	}
	uplink, e := setupUplink()
	if e != nil {
		return b, e
	}
	wan, e := net.InterfaceByName(uplink)
	if e != nil || len(wan.HardwareAddr) != 6 {
		return b, panelError("Проверьте WAN")
	}
	lan, e := net.InterfaceByName("br-lan")
	if e != nil {
		return b, panelError("Нет br-lan")
	}
	addrs, e := lan.Addrs()
	if e != nil {
		return b, e
	}
	b = Binding{Version: 1, WANInterface: uplink, WANMAC: wan.HardwareAddr.String(), Interfaces: []string{"br-lan"}, ProbeGroup: "general"}
	for _, a := range addrs {
		if p, e := netip.ParsePrefix(a.String()); e == nil && p.Addr().Is4() && p.Addr().IsPrivate() {
			if b.LANIP != "" {
				return b, panelError("Нужно однозначное подключение LAN")
			}
			b.LANIP = p.Addr().String()
			b.LANPrefix = p.Masked().String()
		}
	}
	if b.LANIP == "" {
		return b, panelError("Нет локального IPv4")
	}
	return b, nil
}
func SetupStatus() (map[string]any, error) {
	b, e := setupBinding()
	if e != nil {
		return nil, e
	}
	return map[string]any{"schema": 1, "fresh": true, "setup": true, "lan": b.LANIP, "prefix": b.LANPrefix, "sequence": 0, "revision": 0, "engine": PatchedEngineVersion, "core": routing.CompilerVersion, "interfaces": b.Interfaces}, nil
}

func openEditor(s *state.Store, p *PersistentBackend, r state.Record) (*editor, error) {
	if r.Pending != nil || p.binding.DeviceIdentity == "" {
		return nil, panelError("Есть незавершённая операция или нет привязки к плате")
	}
	id := r.Active
	if id == "" {
		id = r.Desired
	}
	if id == "" {
		return nil, panelError("Сначала восстановите активный профиль")
	}
	scoped, e := p.forGeneration(id)
	if e != nil {
		return nil, e
	}
	plan, prepared, _, e := s.PanelPlan(r, true)
	if e != nil {
		return nil, e
	}
	raw, e := s.PanelConfig(r, id)
	if e != nil {
		return nil, e
	}
	b := scoped.binding
	b.Installation = ""
	b.DeviceIdentity = ""
	creds, e := routing.ReopenSplit(prepared.WithGroupSettings(scoped.settings), raw, b.LANIP, b.PriorityGroup, customIDs(b, scoped.settings)...)
	if e != nil {
		return nil, e
	}
	entries := map[string][]string{}
	for _, l := range plan.Model.Lists {
		entries[l.ID] = prepared.Entries(l.ID)
	}
	// FromProviders shares these slices with the baseline used by CompareLists.
	// Deleting the last row of a selection removes both a list and its rule.
	plan.Model.Lists = slices.Clone(plan.Model.Lists)
	plan.Model.Rules = slices.Clone(plan.Model.Rules)
	return &editor{prepared, scoped.settings, plan.Model, b, creds, entries, scoped.feeds}, nil
}

func parseLink(link string) (routing.Endpoint, routing.Credential, error) {
	var ep routing.Endpoint
	var cr routing.Credential
	bad := panelError("Нужна ссылка VLESS Reality, TCP, IPv4, fp=chrome, UUID, pbk, sid и sni")
	u, e := url.Parse(strings.TrimSpace(link))
	if e != nil || u.Scheme != "vless" || u.User == nil || u.Path != "" && u.Path != "/" {
		return ep, cr, bad
	}
	if _, ok := u.User.Password(); ok {
		return ep, cr, bad
	}
	port, e := strconv.Atoi(u.Port())
	ip, f := netip.ParseAddr(u.Hostname())
	if e != nil || f != nil || !ip.Is4() || port < 1 || port > 65535 {
		return ep, cr, bad
	}
	q, e := url.ParseQuery(u.RawQuery)
	if e != nil || q.Get("security") != "reality" {
		return ep, cr, bad
	}
	for k, v := range q {
		if len(v) != 1 {
			return ep, cr, bad
		}
		switch k {
		case "encryption":
			if v[0] != "none" {
				return ep, cr, bad
			}
		case "type":
			if v[0] != "tcp" && v[0] != "raw" {
				return ep, cr, bad
			}
		case "fp":
			if v[0] != "chrome" {
				return ep, cr, bad
			}
		case "headerType":
			if v[0] != "none" {
				return ep, cr, bad
			}
		case "packetEncoding":
			if v[0] != "xudp" {
				return ep, cr, bad
			}
		case "security", "flow", "sid", "pbk", "sni":
		case "spx":
			if v[0] != "/" && v[0] != "" {
				return ep, cr, bad
			}
		default:
			return ep, cr, panelError("В ссылке есть неподдерживаемый параметр Reality")
		}
	}
	sid := q.Get("sid")
	flow := q.Get("flow")
	if flow == "" {
		flow = "none"
	}
	ep = routing.Endpoint{Type: "vless-reality", Owner: "user", Server: ip.String(), Port: port}
	cr = routing.Credential{SchemaVersion: 1, UUID: u.User.Username(), ServerName: q.Get("sni"), PublicKey: q.Get("pbk"), ShortID: &sid, Fingerprint: "chrome", Flow: flow, PacketEncoding: "xudp"}
	return ep, cr, nil
}

func (ed *editor) group(id string) *routing.Group {
	for i := range ed.model.Groups {
		if ed.model.Groups[i].ID == id {
			return &ed.model.Groups[i]
		}
	}
	return nil
}
func (ed *editor) exits(c PanelChange) error {
	m, b := &ed.model, &ed.binding
	touched := map[string]bool{}
	for _, item := range c.Exits {
		if !routingID.MatchString(item.ID) || touched[item.ID] {
			return panelError("Проверьте уникальное имя выхода")
		}
		touched[item.ID] = true
		index := slices.IndexFunc(m.Endpoints, func(e routing.Endpoint) bool { return e.ID == item.ID })
		if item.Server != "" {
			if c.Sequence == 0 || len(c.Exits) != 1 || item.Link != "" || item.Via != "" || item.Group != "" || item.Remove ||
				c.Device != nil || c.Selection != nil || c.RuleOrder != nil || c.Routing != nil || c.Feed != nil ||
				c.Client != "" || c.DNS != "" || c.Upstream != "" || c.Full != nil || len(c.Lists)+len(c.Groups) != 0 {
				return panelError("Измените IP одного существующего подключения отдельно")
			}
			if index < 0 || !m.Endpoints[index].CanChangeIP() {
				return panelError("Выберите вручную добавленное подключение VLESS")
			}
			if routing.ValidateEgressIPs([]string{item.Server}) != nil || m.Endpoints[index].Server == item.Server {
				return panelError("Укажите новый внешний IPv4 сервера без порта")
			}
			m.Endpoints[index].Server = item.Server
			continue
		}
		if item.Remove {
			if index < 0 || item.Link != "" || item.Via != "" || item.Group != "" {
				return panelError("Нельзя удалить выход")
			}
			if ed.settings != nil || c.Routing != nil {
				for _, g := range m.Groups {
					if slices.Contains(g.Members, item.ID) && (c.Routing == nil || !slices.ContainsFunc(c.Routing.Groups, func(op routing.GroupChange) bool {
						return op.ID == g.ID && (op.Op == "delete" || op.Members != nil && !slices.Contains(op.Members, item.ID))
					})) {
						return panelError("Сначала освободите выход в группе")
					}
				}
			}
			m.Endpoints = slices.Delete(m.Endpoints, index, index+1)
			for i, g := range m.Groups {
				m.Groups[i].Members = slices.DeleteFunc(g.Members, func(id string) bool { return id == item.ID })
			}
			continue
		}
		if item.Group != "general" && item.Group != "ai" && item.Group != "transit" && item.Group != "catalog" {
			return panelError("Не указана роль выхода")
		}
		role := b.ProbeGroup
		if item.Group == "ai" {
			if b.PriorityGroup == "" {
				if ed.group("aitools") != nil {
					return panelError("ID aitools уже занят другой группой")
				}
				b.PriorityGroup = "aitools"
			}
			role = b.PriorityGroup
		}
		ep, cr, e := parseLink(item.Link)
		if e != nil {
			return e
		}
		ep.ID = item.ID
		ep.TransitOnly = item.Group == "transit"
		ep.Via = item.Via
		if index >= 0 {
			old := m.Endpoints[index]
			g := ed.group(role)
			if old.TransitOnly != ep.TransitOnly || item.Group != "catalog" && !ep.TransitOnly && (g == nil || !slices.Contains(g.Members, item.ID)) {
				return panelError("Нельзя заменить роль действующего узла")
			}
			ep.Owner = old.Owner
		} else if !ep.TransitOnly && item.Group != "catalog" {
			g := ed.group(role)
			if g == nil {
				m.Groups = append(m.Groups, routing.Group{Owner: "user", ID: role, Mode: "select", OnUnavailable: "block"})
				g = ed.group(role)
			}
			g.Members = append(g.Members, item.ID)
		}
		ref := item.ID
		for i := 0; ; i++ {
			if _, ok := ed.creds[ref]; !ok {
				break
			}
			ref = fmt.Sprintf("web-%d", i)
		}
		ep.CredentialRef = ref
		ed.creds[ref] = cr
		if index >= 0 {
			m.Endpoints[index] = ep
		} else {
			m.Endpoints = append(m.Endpoints, ep)
		}
	}
	seen := map[string]bool{}
	for _, op := range c.Groups {
		role := b.ProbeGroup
		if op.Group == "ai" {
			role = b.PriorityGroup
		} else if op.Group != "general" {
			return panelError("Неверная группа")
		}
		g := ed.group(role)
		if g == nil || seen[role] {
			return panelError("Нет такой группы или она указана дважды")
		}
		seen[role] = true
		if op.Allowed != nil {
			if len(op.Allowed) == 0 {
				return panelError("Нужен хотя бы один разрешённый IP")
			}
			if op.Group == "ai" {
				b.PriorityIPv4s = op.Allowed
			} else {
				b.ExpectedIPv4 = ""
				b.ExpectedIPv4s = op.Allowed
			}
		}
		if op.Mode != "urltest" && (op.Interval != nil || op.Timeout != nil) {
			return panelError("Параметры проверки доступны только при автовыборе")
		}
		if op.Mode == "" && op.Member != "" {
			return panelError("Укажите режим выбора")
		}
		if op.Mode == "select" {
			g.Mode = "select"
			g.ProbeURL = ""
			g.Interval = nil
			g.Timeout = nil
			if op.Member != "" {
				if e := (splitChanges{Select: []selection{{role, op.Member}}}).editExits(m, *b); e != nil {
					return e
				}
			}
		} else if op.Mode == "urltest" {
			if op.Member != "" {
				return panelError("Ручной выход несовместим с автоподбором")
			}
			if g.Mode != "urltest" {
				interval, timeout := 180, 3000
				g.Mode = "urltest"
				g.Interval = &interval
				g.Timeout = &timeout
				g.ProbeURL = "https://www.gstatic.com/generate_204"
			}
			if op.Interval != nil {
				g.Interval = op.Interval
			}
			if op.Timeout != nil {
				g.Timeout = op.Timeout
			}
		} else if op.Mode != "" {
			return panelError("Неверный способ выбора")
		}
	}
	if c.Full != nil {
		return (splitChanges{Full: c.Full}).editExits(m, *b)
	}
	return nil
}

// A whole LAN is opt-in and must match the network discovered on br-lan.
// A stale wizard cannot expand its scope after a network change.
func (b Binding) wholeLAN() bool {
	p, err := netip.ParsePrefix(b.LANPrefix)
	ip, e := netip.ParseAddr(b.LANIP)
	return err == nil && e == nil && ip.Is4() && ip.IsPrivate() && p.Contains(ip) &&
		p.Bits() >= 16 && p.Bits() <= 30 && p.Masked() == p && p.Addr().IsPrivate() &&
		slices.Equal(b.Interfaces, []string{"br-lan"}) && slices.Equal(b.Sources, []string{p.String()})
}
func (b Binding) exampleSource() (string, error) {
	if len(b.Sources) == 1 {
		p, err := netip.ParsePrefix(b.Sources[0])
		if err == nil && p.Bits() == 32 {
			return p.Addr().String(), nil
		}
		if b.wholeLAN() {
			ip := p.Addr().Next()
			if ip.String() == b.LANIP {
				ip = ip.Next()
			}
			return ip.String(), nil
		}
	}
	return "", panelError("Некорректная область LAN")
}

func newEditor(b Binding, c PanelChange) (*editor, error) {
	if c.Client == b.LANPrefix {
		b.Sources = []string{c.Client}
		if !b.wholeLAN() {
			return nil, panelError("Проверьте подсеть br-lan")
		}
	} else {
		client, e := netip.ParseAddr(c.Client)
		prefix, f := netip.ParsePrefix(b.LANPrefix)
		if e != nil || f != nil || !client.Is4() || !prefix.Contains(client) || client.String() == b.LANIP || client == prefix.Masked().Addr() || !prefix.Contains(client.Next()) {
			return nil, panelError("Укажите адрес клиента в локальной сети")
		}
		b.Sources = []string{client.String() + "/32"}
	}
	m := routing.Model{SchemaVersion: 1, Lists: []routing.List{}, Settings: routing.Settings{SourceInterfaces: b.Interfaces, ManagedSources: b.Sources, FinalAction: "direct", BlockIPv6: true}}
	return &editor{routing.Prepared{}, nil, m, b, map[string]routing.Credential{}, map[string][]string{}, nil}, nil
}

func (ed *editor) lists(changes []PanelList) error {
	m := &ed.model
	seen := map[string]bool{}
	for _, x := range changes {
		if seen[x.ID] || !routingID.MatchString(x.ID) {
			return panelError("Проверьте уникальное имя списка")
		}
		seen[x.ID] = true
		for _, r := range m.Rules {
			if r.OverrideOf == nil {
				continue
			}
			if *r.OverrideOf == x.ID && x.Operation == "delete" {
				return panelError("Сначала верните личные выборки источнику или отключите подписку с сохранением списков")
			}
			if r.ListRef == x.ID && x.Operation != "remove" && x.Operation != "move" && x.Operation != "delete" {
				return panelError("Выборку можно перенести или вернуть источнику")
			}
		}
		if x.Operation == "move" && x.Text == "" && x.Kind == "" {
			if err := ed.moveList(x.ID, x.Phase); err != nil {
				return err
			}
			continue
		}
		i := slices.IndexFunc(m.Lists, func(l routing.List) bool { return l.ID == x.ID })
		if x.Operation == "create" {
			if i >= 0 {
				return panelError("Такой список уже есть")
			}
			i = len(m.Lists)
			m.Lists = append(m.Lists, routing.List{ID: x.ID, Owner: "user", Kind: x.Kind, PathRef: x.ID + ".txt"})
			order := 0
			for _, r := range m.Rules {
				if r.Phase == x.Phase && *r.Order >= order {
					order = *r.Order + 1
				}
			}
			rule := routing.Rule{ID: x.ID, Owner: "user", Phase: x.Phase, Order: &order, ListRef: x.ID, Action: "route"}
			switch x.Phase {
			case "normal":
				rule.GroupRef = ed.binding.ProbeGroup
			case "priority":
				rule.GroupRef = ed.binding.PriorityGroup
			case "exclusion":
				rule.Action = "direct"
			case "block":
				rule.Action = "block"
			default:
				return panelError("Выберите назначение списка")
			}
			m.Rules = append(m.Rules, rule)
		} else if i < 0 || x.Kind != "" || x.Phase != "" {
			return panelError("Нет такого списка или изменён его тип")
		}
		if x.Operation == "delete" && x.Text == "" {
			m.Lists = slices.Delete(m.Lists, i, i+1)
			m.Rules = slices.DeleteFunc(m.Rules, func(r routing.Rule) bool { return r.ListRef == x.ID })
			continue
		}
		var lines []string
		for l := range strings.SplitSeq(x.Text, "\n") {
			l = strings.TrimSpace(l)
			if l != "" && !strings.HasPrefix(l, "#") {
				lines = append(lines, l)
			}
		}
		if len(lines) == 0 {
			return panelError("Нужна хотя бы одна запись списка")
		}
		change := listChange{}
		switch x.Operation {
		case "create", "replace":
			ed.contents[x.ID] = nil
			change.Add = lines
		case "add":
			change.Add = lines
		case "remove":
			change.Remove = lines
		default:
			return panelError("Неизвестная операция со списком")
		}
		raw, e := change.data("", m.Lists[i].Kind, ed.contents[x.ID])
		if e != nil {
			return e
		}
		if string(raw) == "\n" && slices.ContainsFunc(m.Rules, func(r routing.Rule) bool { return r.ListRef == x.ID && r.OverrideOf != nil }) {
			if err := ed.lists([]PanelList{{ID: x.ID, Operation: "delete"}}); err != nil {
				return err
			}
			continue
		}
		ed.contents[x.ID] = strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	}
	return nil
}

func (ed *editor) build(c PanelChange) (*Split, error) {
	if c.Device != nil {
		var keys map[string]string
		if c.Device.Peer != "" {
			keys = awgBindings()
		}
		if err := ed.editDevice(c, keys); err != nil {
			return nil, err
		}
	}
	if c.Feed == nil {
		for _, change := range c.Lists {
			for _, f := range ed.feeds {
				if f.owns(change.ID) && change.Operation != "move" {
					return nil, panelError("Сначала отключите подписку или создайте отдельный личный список")
				}
			}
		}
	}
	if c.Sequence != 0 && c.Client != "" {
		return nil, panelError("Нельзя менять область перехвата действующей установки")
	}
	if c.DNS != "" || c.Upstream != "" || c.Sequence == 0 {
		upstream := c.Upstream
		if upstream == "" {
			upstream = c.DNS
		}
		if ip, err := netip.ParseAddr(c.DNS); err != nil || !ip.Is4() {
			return nil, panelError("Для начального DNS нужен IPv4")
		}
		if _, err := routing.DNSAddress(upstream); err != nil {
			return nil, panelError("Укажите IPv4 или https://IPv4/dns-query")
		}
		ed.model.Settings.DNS = routing.DNS{Bootstrap: []string{c.DNS}, Nameservers: []string{upstream}}
	} else if c.Device == nil && c.Selection == nil && c.RuleOrder == nil && c.Routing == nil && c.Feed == nil && len(c.Lists)+len(c.Groups)+len(c.Exits) == 0 && c.Full == nil {
		return nil, panelError("Укажите изменения")
	}
	if e := ed.exits(c); e != nil {
		return nil, e
	}
	if e := ed.lists(c.Lists); e != nil {
		return nil, e
	}
	if c.Selection != nil {
		if c.Sequence == 0 || len(c.Lists) > 0 {
			return nil, panelError("Выберите записи действующего списка отдельно")
		}
		if err := ed.selectEntries(*c.Selection); err != nil {
			return nil, err
		}
	}
	ed.model.SyncSelectionSchema()
	if c.RuleOrder != nil {
		if err := ed.model.Reorder(c.RuleOrder); err != nil {
			return nil, err
		}
	}
	if len(ed.model.Settings.Devices) > 0 || ed.settings != nil || c.Selection != nil || c.Routing != nil || slices.ContainsFunc(c.Exits, func(x PanelExit) bool { return x.Group == "catalog" }) {
		channels, e := resolvedChannels(ed.model, ed.creds)
		if e != nil {
			return nil, e
		}
		policy, e := catalogPolicy(ed.binding, ed.settings, channels)
		if e != nil {
			return nil, e
		}
		var changes routing.GroupChanges
		if c.Routing != nil {
			changes = *c.Routing
		}
		m, settings, e := policy.Edit(ed.model, changes)
		if e != nil {
			return nil, e
		}
		// A temporary dependent group must leave no synthetic labels behind.
		if len(ed.model.Settings.Devices) == 0 && slices.ContainsFunc(changes.Groups, func(v routing.GroupChange) bool { return v.Op == "delete" }) && validateSplitGroups(m, ed.binding) == nil && !slices.ContainsFunc(settings, func(v routing.GroupSettings) bool {
			return v.Name != v.ID || v.Geo != nil || v.Follow || v.ViVPN != nil
		}) {
			settings = nil
		}
		ed.model, ed.settings = m, settings
	}
	if e := routing.Validate(ed.model); e != nil {
		return nil, e
	}
	return ed.compileProfile(c.Sequence)
}

func (ed *editor) compileProfile(sequence uint64) (*Split, error) {
	files := map[string][]byte{"binding.json": pretty(ed.binding), "routing.json": pretty(ed.model)}
	for _, ep := range ed.model.Endpoints {
		files["credentials/"+ep.CredentialRef+".json"] = pretty(ed.creds[ep.CredentialRef])
	}
	for _, l := range ed.model.Lists {
		key := "lists/" + l.PathRef
		if files[key] != nil {
			return nil, panelError("Списки разделяют один файл")
		}
		files[key] = []byte(strings.Join(ed.contents[l.ID], "\n") + "\n")
	}
	tmp, e := os.MkdirTemp("", "warren-panel-")
	if e != nil {
		return nil, e
	}
	defer os.RemoveAll(tmp)
	dir := filepath.Join(tmp, "input")
	if e = routing.WriteBundle(dir, files); e != nil {
		return nil, e
	}
	if e = os.MkdirAll(filepath.Join(dir, "lists"), 0700); e != nil {
		return nil, e
	}
	next, e := loadSplit(dir, ed.settings)
	if e != nil {
		return nil, e
	}
	general, e := ed.binding.expectedExits()
	if e != nil {
		return nil, e
	}
	next.policy = pretty(exitPolicy{ed.settings, ed.feeds, general, ed.binding.PriorityIPv4s, ed.binding.PriorityGroup})
	if len(next.policy) > 8192 {
		return nil, panelError("Превышен размер настроек групп и подписок")
	}
	next.sequence = sequence
	return next, nil
}
