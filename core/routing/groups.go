package routing

import (
	"maps"
	"net/netip"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Only these fixed, credential-free conflicts may cross the panel boundary.
var (
	errGroupInUse      = conflict("Перенесите списки и правила в другую группу перед удалением.")
	errGroupIP         = conflict("Этот внешний IPv4 уже разрешён другой группе. Сначала уберите его из её настроек.")
	errGroupChannel    = conflict("Выход уже занят другой группой. Сначала освободите его или выберите другой выход.")
	errGroupCatalog    = conflict("Поиск по свободным выходам уже включён для другой группы. Выберите собственный пул.")
	errGroupDuplicates = conflict("Уберите дубликаты каналов перед поиском по каталогу.")
)

func GroupConflictHint(err error) string {
	switch err {
	case errGroupInUse, errGroupIP, errGroupChannel, errGroupCatalog, errGroupDuplicates:
		return err.Error()
	}
	return ""
}

// GroupDraft is an offline editor, never a staging bundle. It shares immutable
// list snapshots with Prepared but does not expose a compilable Prepared.
type GroupDraft struct {
	p              Prepared
	main, priority string
	labels         map[string]string
	allowed        map[string][]string
	channels       map[string]string
}

// GroupChanges is a transaction against a single immutable draft. List
// assignments are edits to existing rules, not a second source of membership.
type GroupChanges struct {
	Groups      []GroupChange `json:"groups,omitempty"`
	Assignments []Assignment  `json:"assignments,omitempty"`
}
type GroupChange struct {
	ViVPN      *ViVPNPolicy `json:"vivpn,omitempty"`
	PathPolicy *PathPolicy  `json:"path_policy,omitempty"`
	Failover   *string      `json:"failover,omitempty"`
	Geo        *GeoFilter   `json:"geo,omitempty"`
	Op         string       `json:"op"`
	ID         string       `json:"id"`
	Name       *string      `json:"name,omitempty"`
	Mode       string       `json:"mode,omitempty"`
	Template   string       `json:"template_ref,omitempty"`
	Members    []string     `json:"members,omitempty"`
	Allowed    []string     `json:"expected_egress_ipv4s,omitempty"`
}
type Assignment struct {
	ListRef  string `json:"list_ref"`
	GroupRef string `json:"group_ref"`
}

// GroupView contains no IP allowlists, probes, server names or credentials.
type GroupView struct {
	ID           string      `json:"id"`
	Name         string      `json:"name"`
	Role         string      `json:"role"`
	Mode         string      `json:"mode"`
	Members      []string    `json:"members"`
	AllowedCount int         `json:"allowed_ip_count"`
	Rules        []GroupRule `json:"rules"`
}

type GroupRule struct {
	ID      string `json:"id"`
	ListRef string `json:"list_ref,omitempty"`
	Phase   string `json:"phase"`
	Order   int    `json:"order"`
	Scoped  bool   `json:"scoped"`
}

func ValidateEgressIPs(values []string) error {
	if len(values) == 0 || len(values) > 16 {
		return invalid("expected_egress_ipv4s", "нужно от 1 до 16 адресов")
	}
	seen := map[string]bool{}
	for _, v := range values {
		ip, e := netip.ParseAddr(v)
		if e != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.String() != v || seen[v] {
			return invalid("expected_egress_ipv4s", "неверный или повторный IPv4")
		}
		seen[v] = true
	}
	return nil
}

// NewGroupDraft imports a validated v1 split. Channel IDs are opaque endpoint
// representatives assigned after resolving credential aliases in the loader.
func NewGroupDraft(p Prepared, main, priority string, allowed map[string][]string, channels map[string]string) (GroupDraft, error) {
	if p.snapshots == nil || main == "" || main == priority {
		return GroupDraft{}, invalid("groups", "нужен загруженный профиль с раздельными ролями")
	}
	d := GroupDraft{
		p: p, main: main, priority: priority,
		labels: map[string]string{}, allowed: map[string][]string{}, channels: maps.Clone(channels),
	}
	for _, g := range p.model.Groups {
		if g.ID != main && g.ID != priority {
			return GroupDraft{}, invalid("groups", "лишняя роль в исходном профиле")
		}
		d.labels[g.ID] = g.ID
		d.allowed[g.ID] = slices.Clone(allowed[g.ID])
	}
	if err := d.validate(); err != nil {
		return GroupDraft{}, err
	}
	return d, nil
}

func (d GroupDraft) validate() error {
	if d.labels[d.main] == "" || d.priority != "" && d.labels[d.priority] == "" {
		return conflict("нельзя удалить системную группу")
	}
	if err := Validate(d.p.model); err != nil {
		return err
	}
	names := map[string]bool{}
	exits := map[string]string{}
	ips := map[string]string{}
	for _, g := range d.p.model.Groups {
		name := d.labels[g.ID]
		if !validGroupName(name) || names[strings.ToLower(name)] {
			return invalid("groups.name", "нужно уникальное название группы до 64 символов")
		}
		names[strings.ToLower(name)] = true
		if g.Special() {
			if g.ID == d.priority || g.ID == d.main || len(d.allowed[g.ID]) != 0 || g.Mode == "follow" && d.main != "general" {
				return invalid("groups", "специальный выход доступен только отдельной пользовательской группе")
			}
			continue
		}
		if err := ValidateEgressIPs(d.allowed[g.ID]); err != nil {
			return err
		}
		for _, ip := range d.allowed[g.ID] {
			if ips[ip] != "" {
				return errGroupIP
			}
			ips[ip] = g.ID
		}
		for _, id := range g.Members {
			ch := d.channels[id]
			if ch == "" {
				return invalid("groups.members", "неизвестный канал выхода")
			}
			if prev := exits[ch]; prev != "" && prev != g.ID {
				return errGroupChannel
			}
			exits[ch] = g.ID
		}
	}
	for _, r := range d.p.model.Rules {
		usesMain := r.Phase == "normal" || r.Phase == "device"
		if r.Action == "route" && r.Phase != "override" && (r.GroupRef == d.main) != usesMain {
			return invalid("rules", "назначение несовместимо с приоритетом правила")
		}
	}
	return nil
}

func validGroupName(s string) bool {
	if !utf8.ValidString(s) || s == "" || strings.TrimSpace(s) != s || utf8.RuneCountInString(s) > 64 {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

func (d GroupDraft) Groups() []GroupView {
	rules := map[string][]GroupRule{}
	for _, r := range d.p.model.Rules {
		if r.GroupRef != "" {
			rules[r.GroupRef] = append(rules[r.GroupRef], GroupRule{ID: r.ID, ListRef: r.ListRef, Phase: r.Phase, Order: *r.Order, Scoped: len(r.SourceCIDRs) != 0})
		}
	}
	out := make([]GroupView, 0, len(d.p.model.Groups))
	for _, g := range d.p.model.Groups {
		role := "custom"
		switch g.ID {
		case d.main:
			role = "general"
		case d.priority:
			role = "priority"
		}
		out = append(out, GroupView{
			ID: g.ID, Name: d.labels[g.ID], Role: role, Mode: g.Mode,
			Members: slices.Clone(g.Members), AllowedCount: len(d.allowed[g.ID]),
			Rules: append([]GroupRule{}, rules[g.ID]...),
		})
	}
	return out
}
func (d GroupDraft) Explain(q Query) (Decision, error) { return d.p.Explain(q) }

// Edit validates the complete result, allowing pool transfers and reassignment
// before deletion in one transaction. Nothing mutates the previous draft.
func (d GroupDraft) Edit(changes GroupChanges) (GroupDraft, error) {
	if d.p.snapshots == nil {
		return GroupDraft{}, invalid("groups", "нужен исходный профиль")
	}
	for _, op := range changes.Groups {
		if op.PathPolicy != nil || op.Geo != nil || op.Failover != nil {
			return GroupDraft{}, invalid("geo", "нужен редактор каталога LuCI")
		}
	}
	return d.edit(changes)
}
func (d GroupDraft) edit(changes GroupChanges) (GroupDraft, error) {
	if len(changes.Groups) > 128 || len(changes.Assignments) > 256 {
		return GroupDraft{}, invalid("groups", "нет профиля или слишком много правок")
	}
	next := d
	// Edits replace member lists and rule fields, never their backing data.
	next.p.model.Groups = slices.Clone(d.p.model.Groups)
	next.labels = maps.Clone(d.labels)
	next.allowed = maps.Clone(d.allowed)
	touched := map[string]bool{}
	for _, op := range changes.Groups {
		if touched[op.ID] || !idPattern.MatchString(op.ID) {
			return GroupDraft{}, invalid("groups.id", "неверный или повторный ID группы")
		}
		touched[op.ID] = true
		if err := next.changeGroup(op, d.p.model.Groups); err != nil {
			return GroupDraft{}, err
		}
	}
	rules, err := ReassignLists(next.p.model, d.main, changes.Assignments)
	if err != nil {
		return GroupDraft{}, err
	}
	next.p.model.Rules = rules
	for _, r := range rules {
		if r.GroupRef != "" && next.labels[r.GroupRef] == "" {
			return GroupDraft{}, errGroupInUse
		}
	}
	if err := next.validate(); err != nil {
		return GroupDraft{}, err
	}
	next.p.model = normalize(next.p.model)
	return next, nil
}

func (d *GroupDraft) changeGroup(op GroupChange, original []Group) error {
	if op.Template != "" && (op.Op != "create" || op.Mode != "") {
		return invalid("template_ref", "образец заменяет выбор режима при создании группы")
	}
	m := &d.p.model
	i := slices.IndexFunc(m.Groups, func(g Group) bool { return g.ID == op.ID })
	hasFields := op.ViVPN != nil || op.PathPolicy != nil || op.Failover != nil || op.Geo != nil || op.Name != nil || op.Mode != "" || op.Members != nil || op.Allowed != nil
	switch op.Op {
	case "create":
		if i >= 0 || op.Name == nil || (op.Mode == "" && op.Template == "") {
			return invalid("groups", "для новой группы нужны свободный ID, название и режим или образец")
		}
		i = len(m.Groups)
		added := Group{ID: op.ID, Owner: "user", OnUnavailable: "block"}
		if op.Template != "" {
			from := slices.IndexFunc(original, func(g Group) bool { return g.ID == op.Template })
			if from < 0 {
				return invalid("template_ref", "нет такой группы в исходном профиле")
			}
			source := original[from]
			added.Mode, added.ProbeURL = source.Mode, source.ProbeURL
			added.Interval, added.Timeout = source.Interval, source.Timeout
		}
		m.Groups = append(m.Groups, added)
	case "update", "delete":
		if i < 0 || m.Groups[i].Owner != "user" {
			return conflict("группа отсутствует или принадлежит другому владельцу")
		}
		if op.Op == "delete" {
			if hasFields || op.ID == d.main || op.ID == d.priority {
				return conflict("нельзя удалить системную группу или совместить удаление с изменением")
			}
			m.Groups = slices.Delete(m.Groups, i, i+1)
			delete(d.labels, op.ID)
			delete(d.allowed, op.ID)
			return nil
		}
		if !hasFields {
			return invalid("groups", "пустая правка")
		}
	default:
		return invalid("groups.op", "неизвестное действие")
	}
	g := &m.Groups[i]
	if op.ViVPN != nil {
		g.ViVPN = op.ViVPN
	}
	if op.Mode != "" && op.Mode != "vivpn" && op.ViVPN == nil {
		g.ViVPN = nil
	}
	if op.Mode == "follow" || op.Mode == "vivpn" {
		if op.Geo != nil || op.Failover != nil || op.PathPolicy != nil || len(op.Allowed) != 0 || len(op.Members) != 0 {
			return conflict("У специального выхода нет собственного пула VPS.")
		}
		g.Members = []string{}
		delete(d.allowed, g.ID)
	}
	if op.Name != nil {
		d.labels[op.ID] = *op.Name
	}
	if op.Allowed != nil {
		if op.ID == d.main || op.ID == d.priority {
			return conflict("изменение IP системной роли требует отдельной операции")
		}
		d.allowed[op.ID] = slices.Clone(op.Allowed)
	}
	if op.Members != nil {
		g.Members = slices.Clone(op.Members)
	}
	if op.Mode != "" && op.Mode != g.Mode {
		g.Mode = op.Mode
		g.ProbeURL, g.Interval, g.Timeout = "", nil, nil
		if g.Mode == "urltest" {
			g.ProbeURL = "https://www.gstatic.com/generate_204"
			g.Interval, g.Timeout = new(180), new(3000)
		}
	}
	return nil
}

// ReassignLists is shared by the v1 subscription editor and v2 draft.
// Only an unambiguous, unscoped list rule can be moved. Within one phase
// preserve its original order, otherwise append it after the existing rules.
func ReassignLists(m Model, main string, items []Assignment) ([]Rule, error) {
	out := slices.Clone(m.Rules)
	if len(items) == 0 {
		return out, nil
	}
	groups := map[string]bool{}
	for _, g := range m.Groups {
		groups[g.ID] = true
	}
	if main == "" || !groups[main] {
		return nil, invalid("assignments", "нет общей группы")
	}
	rules := map[string]*Rule{}
	last := map[string]int64{"normal": -1, "priority": -1}
	for i := range out {
		r := &out[i]
		if r.Order == nil {
			return nil, invalid("order", "нет порядка правила")
		}
		if _, ok := rules[r.ListRef]; ok {
			rules[r.ListRef] = nil
		} else {
			rules[r.ListRef] = r
		}
		last[r.Phase] = max(last[r.Phase], int64(*r.Order))
	}
	seen := map[string]bool{}
	for _, a := range items {
		r := rules[a.ListRef]
		if !groups[a.GroupRef] {
			return nil, invalid("assignments.group_ref", "группа не найдена")
		}
		if seen[a.ListRef] {
			return nil, invalid("assignments.list_ref", "список назначен дважды")
		}
		if a.ListRef == "" || r == nil || r.Action != "route" || len(r.SourceCIDRs) != 0 {
			return nil, invalid("assignments.list_ref", "для переноса нужен список с одним общим правилом маршрутизации")
		}
		seen[a.ListRef] = true
		phase := "priority"
		if a.GroupRef == main {
			phase = "normal"
		}
		if phase != r.Phase && r.Phase != "override" {
			last[phase]++
			if last[phase] > 2147483647 {
				return nil, conflict("нет свободного порядка в целевой фазе")
			}
			r.Phase, r.Order = phase, new(int(last[phase]))
		}
		r.GroupRef = a.GroupRef
	}
	return out, nil
}
