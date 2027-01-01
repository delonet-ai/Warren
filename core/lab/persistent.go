package lab

import (
	"bytes"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"warren/core/routing"
	"warren/core/state"
)

const PersistentRoot = "/etc/warren/routing-generations"
const runtimeHome = "/var/run/warren-w3"
const engineService = "warren-routing-engine"
const PatchedEngineSHA256 = "6c35c07d46be9b1fc49ba12789488a5a211089cd31dc13443b3c5663d0c327f4"

var routingID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

// Binding fixes the interception scope across generations. Changing this scope
// requires explicit recovery and a future migration operation, not stage/apply.
type Binding struct {
	Version        int      `json:"version"`
	Installation   string   `json:"installation,omitempty"`
	DeviceIdentity string   `json:"device_identity_sha256,omitempty"`
	WANInterface   string   `json:"wan_interface"`
	WANMAC         string   `json:"expected_wan_mac"`
	LANIP          string   `json:"lan_ip"`
	LANPrefix      string   `json:"lan_prefix"`
	Interfaces     []string `json:"interfaces"`
	Sources        []string `json:"sources"`
	ProbeGroup     string   `json:"probe_group"`
	ExpectedIPv4   string   `json:"expected_egress_ipv4,omitempty"`
	ExpectedIPv4s  []string `json:"expected_egress_ipv4s,omitempty"`
	PriorityGroup  string   `json:"priority_group,omitempty"`
	PriorityIPv4s  []string `json:"priority_egress_ipv4s,omitempty"`
}

func (b Binding) spec() Spec {
	return Spec{Version: 1, Mode: "isolated-w2-lab", Token: b.Installation,
		WANInterface: b.WANInterface, ExpectedWANMAC: b.WANMAC, LANIP: b.LANIP, LANPrefix: b.LANPrefix,
		Interfaces: b.Interfaces, Sources: b.Sources, EngineVersion: PatchedEngineVersion, EngineSHA256: PatchedEngineSHA256,
		Artifacts: map[string]string{"bin/mihomo": PatchedEngineSHA256, "engine/mihomo.yaml": PatchedEngineSHA256},
		Targets:   []Target{{IP: "192.0.2.1", Port: 443}}}
}
func (b Binding) validate() error {
	if b.Version != 1 ||
		!routingID.MatchString(b.ProbeGroup) || b.WANMAC != strings.ToLower(b.WANMAC) {
		return failure(2, "неверная привязка W3 runtime")
	}
	main, e := b.expectedExits()
	if e != nil {
		return e
	}
	if b.PriorityGroup != "" || len(b.PriorityIPv4s) > 0 {
		if !routingID.MatchString(b.PriorityGroup) || b.PriorityGroup == b.ProbeGroup {
			return failure(2, "нужна отдельная приоритетная группа")
		}
		if _, err := (Binding{ExpectedIPv4s: b.PriorityIPv4s}).expectedExits(); err != nil {
			return err
		}
		for _, ip := range b.PriorityIPv4s {
			if slices.Contains(main, ip) {
				return failure(2, "общий IP не позволяет проверить разделение выходов")
			}
		}
	}
	if b.DeviceIdentity != "" && !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(b.DeviceIdentity) {
		return failure(2, "неверная аппаратная привязка runtime")
	}
	s := b.spec()
	return s.Validate()
}

func (b Binding) expectedExits() ([]string, error) {
	values := b.ExpectedIPv4s
	if b.ExpectedIPv4 != "" {
		if len(values) != 0 {
			return nil, failure(2, "нужно одно поле expected egress")
		}
		values = []string{b.ExpectedIPv4}
	}
	if err := routing.ValidateEgressIPs(values); err != nil {
		return nil, err
	}
	return values, nil
}

// privateFile deliberately does not include the failing path or file contents in
// errors: engine paths and configs can carry private operational information.
func privateFile(path string, limit int64) ([]byte, error) {
	f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if e != nil {
		return nil, failure(4, "приватный файл недоступен")
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > limit {
		return nil, failure(2, "неверные права, тип или размер приватного файла")
	}
	if owner, ok := st.Sys().(*syscall.Stat_t); !ok || owner.Uid != uint32(os.Geteuid()) {
		return nil, failure(2, "чужой приватный файл")
	}
	b := make([]byte, st.Size())
	_, e = f.ReadAt(b, 0)
	if len(b) == 0 {
		e = nil
	}
	return b, e
}
func privateDir(path string) error {
	st, e := os.Lstat(path)
	if e != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return failure(2, "нужен приватный каталог runtime")
	}
	if owner, ok := st.Sys().(*syscall.Stat_t); !ok || owner.Uid != uint32(os.Geteuid()) {
		return failure(2, "чужой каталог runtime")
	}
	return nil
}
func syncDirectory(path string) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}
func atomicPrivate(path string, b []byte) error {
	return atomicMode(path, b, 0600)
}
func atomicMode(path string, b []byte, mode os.FileMode) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".write-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = f.Chmod(mode); e == nil {
		_, e = f.Write(b)
	}
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	if e = os.Rename(f.Name(), path); e != nil {
		return e
	}
	return syncDirectory(filepath.Dir(path))
}

func BindPersistent(root, input string) error {
	if root != PersistentRoot {
		return failure(2, "W3 runtime поддерживает только фиксированный root тестового роутера")
	}
	s, e := state.Open(root)
	if e != nil {
		return e
	}
	snapshot, e := s.Status()
	if e != nil {
		return e
	}
	if snapshot.Record.Enabled || snapshot.Record.Pending != nil {
		return failure(3, "сначала нужно явное восстановление")
	}
	data, e := privateFile(input, 65536)
	if e != nil {
		return e
	}
	var b Binding
	if e = routing.DecodeObject(data, &b); e != nil || b.Installation != "" || b.DeviceIdentity != "" {
		return failure(2, "неверный вход привязки runtime")
	}
	b.Installation = snapshot.Record.Installation
	if e = b.validate(); e != nil {
		return e
	}
	if e = inspectNative(b.spec()); e != nil {
		return e
	}
	// The binding claims fixed resources only when they are unoccupied.
	c := &Controller{spec: b.spec(), runner: Native{}}
	backend := &PersistentBackend{c: c, binding: b, root: root}
	if rule, route, e := backend.kernelInventory(); e != nil || rule || route {
		if e != nil {
			return e
		}
		return failure(3, "ресурсы policy routing уже заняты")
	}
	if owned, e := c.owned(); e != nil || owned {
		if e != nil {
			return e
		}
		return failure(3, "ресурсы nft уже заняты")
	}
	f, e := os.OpenFile(filepath.Join(root, "platform.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return failure(3, "привязка уже существует или недоступна")
	}
	_, e = f.Write(pretty(b))
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return syncDirectory(root)
}

type PersistentBackend struct {
	settings   []routing.GroupSettings
	feeds      []subscription
	c          *Controller
	binding    Binding
	root, work string
	probeHTTP  func() error
	probeDNS   func(state.View, bool) error
	waitGone   func(int) error
	ready      func(state.View) bool
	systemRoot string // test filesystem only; native constructor leaves this empty
}

func OpenPersistent(root string) (*state.Store, *PersistentBackend, error) {
	if root != PersistentRoot {
		return nil, nil, failure(2, "W3 runtime поддерживает только фиксированный root тестового роутера")
	}
	s, e := state.Open(root)
	if e != nil {
		return nil, nil, e
	}
	data, e := privateFile(filepath.Join(root, "platform.json"), 65536)
	if e != nil {
		return nil, nil, e
	}
	var b Binding
	if e = routing.DecodeObject(data, &b); e != nil {
		return nil, nil, failure(2, "повреждена привязка runtime")
	}
	if e = b.validate(); e != nil {
		return nil, nil, e
	}
	snapshot, e := s.Status()
	// A corrupt journal must still permit holding the independently bound scope.
	if e == nil && snapshot.Record.Installation != b.Installation {
		return nil, nil, failure(3, "привязка принадлежит другому хранилищу")
	}
	if e = inspectBoundDevice(b); e != nil {
		return nil, nil, e
	}
	spec := b.spec()
	spec.Mode = "isolated-w3-runtime"
	backend := &PersistentBackend{c: &Controller{spec: spec, runner: Native{}}, binding: b, root: root,
		work: filepath.Join(runtimeHome, b.Installation)}
	return s, backend, nil
}

func equalScope(a, b []string) bool {
	x, y := append([]string{}, a...), append([]string{}, b...)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}
func (p *PersistentBackend) config(v state.View) ([]byte, error) {
	p, err := p.forGeneration(v.ID)
	if err != nil {
		return nil, err
	}
	if v.EngineBuild != PatchedEngineVersion || v.EngineSHA256 != PatchedEngineSHA256 {
		return nil, failure(2, "W3 требует закреплённый crash-safe движок")
	}
	m, e := routing.ReadModel(filepath.Join(v.EngineHome, "model.json"))
	if e != nil {
		return nil, e
	}
	if !equalScope(m.Settings.SourceInterfaces, p.binding.Interfaces) || !equalScope(m.Settings.ManagedSources, p.binding.Sources) {
		return nil, failure(3, "поколение меняет закреплённую область перехвата")
	}
	found := false
	for _, g := range m.Groups {
		if g.ID == p.binding.ProbeGroup {
			found = true
		}
	}
	if !found {
		return nil, failure(2, "группа post-check отсутствует")
	}
	if p.settings != nil {
		channels := map[string]string{}
		for _, ep := range m.Endpoints {
			channels[ep.ID] = ep.ID
		}
		policy, err := catalogPolicy(p.binding, p.settings, channels)
		if err != nil {
			return nil, err
		}
		if err = policy.Validate(m); err != nil {
			return nil, err
		}
		if err = validateManagedScope(m, p.binding); err != nil {
			return nil, err
		}
	} else if p.binding.PriorityGroup != "" {
		if err := validateSplitGroups(m, p.binding); err != nil {
			return nil, err
		}
	}
	for _, ep := range m.Endpoints {
		ip, e := netip.ParseAddr(ep.Server)
		if e != nil || !ip.Is4() {
			return nil, failure(2, "первый W3 runtime требует числовые IPv4 endpoints")
		}
	}
	b, e := privateFile(filepath.Join(v.EngineHome, "mihomo.yaml"), 8<<20)
	if e != nil {
		return nil, e
	}
	if bytes.Contains(b, []byte("\n\"listeners\":")) ||
		!bytes.Contains(b, []byte("  \"listen\": \""+p.binding.LANIP+":1053\"\n")) ||
		!bytes.Contains(b, []byte("  \"store-fake-ip\": true\n")) {
		return nil, failure(2, "нужен lab bundle с LAN DNS и persistent FakeIP, без listeners")
	}
	if p.binding.PriorityGroup != "" && !bytes.Contains(b, []byte(`"name": "`+routing.PriorityGate+`"`)) {
		return nil, failure(2, "нет защиты приоритетной группы")
	}
	extra := customIDs(p.binding, p.settings)
	for _, id := range extra {
		if !bytes.Contains(b, []byte(`"name": "`+routing.GateName(id, p.binding.PriorityGroup)+`"`)) {
			return nil, failure(2, "нет защиты пользовательской группы")
		}
	}
	if len(m.Settings.Devices) > 0 && (p.settings == nil || p.binding.ProbeGroup != "general") {
		return nil, failure(2, "права устройств требуют управляемого профиля")
	}
	if p.settings != nil && p.binding.ProbeGroup == "general" {
		b, e = routing.WithAWGRules(b, p.binding.ProbeGroup, p.binding.PriorityGroup, extra)
		if e != nil {
			return nil, e
		}
		if slices.ContainsFunc(m.Settings.Devices, func(d routing.DeviceAccess) bool { return d.Peer != "" }) {
			b, e = bindDevices(b, m.Settings.Devices, awgBindings())
			if e != nil {
				return nil, e
			}
		}
		return append(b, routing.AWGListeners(p.binding.ProbeGroup, p.binding.PriorityGroup, p.settings, extra...)...), nil
	}
	return append(b, routing.ManagedListeners(p.binding.ProbeGroup, p.binding.PriorityGroup, p.settings, extra...)...), nil
}

// workspace is always a mutable copy. Neither -t nor the running engine writes
// into a stored generation. The shared cache is linked only after the old engine
// has fully exited, never by syntax checking a candidate.
func (p *PersistentBackend) workspace(v state.View, dir string) error {
	config, e := p.config(v)
	if e != nil {
		return e
	}
	if e = os.Mkdir(dir, 0700); e != nil {
		return e
	}
	for _, name := range []string{"run", "lists"} {
		if e = os.Mkdir(filepath.Join(dir, name), 0700); e != nil {
			return e
		}
	}
	if e = os.WriteFile(filepath.Join(dir, "mihomo.yaml"), config, 0600); e != nil {
		return e
	}
	m, e := routing.ReadModel(filepath.Join(v.EngineHome, "model.json"))
	if e != nil {
		return e
	}
	for _, l := range m.Lists {
		name := "lst-" + l.ID + ".txt"
		b, e := privateFile(filepath.Join(v.EngineHome, "lists", name), 8<<20)
		if e != nil {
			return e
		}
		if e = os.WriteFile(filepath.Join(dir, "lists", name), b, 0600); e != nil {
			return e
		}
	}
	return nil
}
func (p *PersistentBackend) ensureWork() error {
	base := filepath.Dir(p.work)
	if e := os.Mkdir(base, 0700); e != nil && !os.IsExist(e) {
		return e
	}
	if e := privateDir(base); e != nil {
		return e
	}
	if e := os.Mkdir(p.work, 0700); e != nil && !os.IsExist(e) {
		return e
	}
	return privateDir(p.work)
}
