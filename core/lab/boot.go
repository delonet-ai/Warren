package lab

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"warren/core/routing"
	"warren/core/state"
)

const bootInclude = "/usr/share/nftables.d/ruleset-post/90-warren-w3.nft"
const bootGuardInit = "/etc/init.d/warren-routing-guard"
const bootCoreInit = "/etc/init.d/warren-routing-core"
const firewallInit = "/etc/init.d/firewall"
const firewallStop = "/usr/libexec/warren-routing-firewall-stop"

var bootPins = []string{"/etc/init.d/sysctl", "/sbin/netifd", "/sbin/fw4", bootGuardInit, bootCoreInit, firewallStop}
var forwardingKeys = []string{"net/ipv4/ip_forward", "net/ipv6/conf/all/forwarding", "net/ipv6/conf/default/forwarding", "net/ipv4/conf/all/accept_redirects"}

type bootRecord struct {
	Version            int               `json:"version"`
	Installation       string            `json:"installation"`
	Phase              string            `json:"phase"`
	CoreDisablePending bool              `json:"core_disable_pending,omitempty"`
	Before             string            `json:"sysctl_before"`
	BeforeMode         uint32            `json:"sysctl_before_mode"`
	FirewallBefore     string            `json:"firewall_before"`
	AfterSHA           string            `json:"sysctl_after_sha256"`
	GuardSHA           string            `json:"guard_sha256"`
	Pins               map[string]string `json:"pins"`
	Forwarding         map[string]string `json:"forwarding_before"`
}

func patchedFirewall(before string) ([]byte, error) {
	if strings.Count(before, "\n\tfw4 flush\n") != 1 {
		return nil, failure(2, "неподдержанный firewall stop_service")
	}
	return []byte(strings.Replace(before, "\n\tfw4 flush\n", "\n\t"+firewallStop+"\n", 1)), nil
}

func (p *PersistentBackend) system(path string) string {
	if p.systemRoot == "" {
		return path
	}
	return filepath.Join(p.systemRoot, strings.TrimPrefix(path, "/"))
}
func (p *PersistentBackend) bootPath(name string) string { return filepath.Join(p.root, "boot", name) }
func systemRead(path string, limit int64) ([]byte, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, failure(4, "системный файл недоступен")
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Size() > limit || st.Mode().Perm()&0022 != 0 {
		return nil, failure(2, "неверный системный файл")
	}
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil || int64(len(b)) > limit {
		return nil, failure(4, "не удалось прочитать системный файл")
	}
	return b, nil
}

func ownedSystemRead(path string, limit int64) ([]byte, error) {
	st, e := os.Lstat(path)
	if e != nil {
		return nil, e
	}
	if !st.Mode().IsRegular() {
		return nil, failure(3, "тип owned-файла изменился")
	}
	return systemRead(path, limit)
}
func bootSysctl(before []byte, owner string) []byte {
	b := append([]byte{}, before...)
	if len(b) > 0 && b[len(b)-1] != '\n' {
		b = append(b, '\n')
	}
	return append(b, []byte("# BEGIN WARREN W3 "+owner+"\nnet.ipv4.ip_forward=0\nnet.ipv6.conf.all.forwarding=0\nnet.ipv6.conf.default.forwarding=0\n# END WARREN W3 "+owner+"\n")...)
}
func (p *PersistentBackend) bootRules() []byte {
	return []byte("add table inet " + Table + "\n" + rules(p.c.spec, false, true))
}
func bootIncludeBytes() []byte { return []byte("include \"" + PersistentRoot + "/boot/guard.nft\"\n") }
func (p *PersistentBackend) readBoot() (bootRecord, error) {
	var r bootRecord
	if _, e := os.Lstat(p.bootPath("manifest.json")); os.IsNotExist(e) {
		return r, nil
	}
	if e := privateDir(p.bootPath("")); e != nil {
		return r, e
	}
	b, e := privateFile(p.bootPath("manifest.json"), 2<<20)
	if e != nil {
		return r, e
	}
	if e = routing.DecodeObject(b, &r); e != nil {
		return r, failure(2, "повреждён boot manifest")
	}
	if r.Version != 1 || r.Installation != p.binding.Installation || (r.Phase != "preparing" && r.Phase != "armed" && r.Phase != "disarmed") || len(r.Before) > 1<<20 || r.BeforeMode != 0644 || len(r.Pins) != len(bootPins) || len(r.Forwarding) != len(forwardingKeys) || r.AfterSHA != digest(bootSysctl([]byte(r.Before), r.Installation)) || r.GuardSHA != digest(p.bootRules()) {
		return r, failure(2, "неверный boot manifest")
	}
	if _, e := patchedFirewall(r.FirewallBefore); e != nil {
		return r, e
	}
	if r.CoreDisablePending && r.Phase != "disarmed" {
		return r, failure(2, "неверная фаза отключения автозапуска")
	}
	for _, path := range bootPins {
		if !hex256.MatchString(r.Pins[path]) {
			return r, failure(2, "неполные boot pins")
		}
	}
	for _, key := range forwardingKeys {
		if r.Forwarding[key] != "0" && r.Forwarding[key] != "1" {
			return r, failure(2, "неверный sysctl snapshot")
		}
	}
	return r, nil
}

func optionalOwned(path string, expected []byte) error {
	st, e := os.Lstat(path)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	if !st.Mode().IsRegular() {
		return failure(3, "чужой тип owned-файла")
	}
	b, e := systemRead(path, 2<<20)
	if e != nil {
		return e
	}
	if !bytes.Equal(b, expected) {
		return failure(3, "owned-файл изменён")
	}
	return nil
}
func (p *PersistentBackend) saveBoot(r bootRecord) error {
	return atomicPrivate(p.bootPath("manifest.json"), pretty(r))
}
func (p *PersistentBackend) checkBootPins(r bootRecord) error {
	for _, path := range bootPins {
		b, e := systemRead(p.system(path), 4<<20)
		if e != nil {
			return e
		}
		if digest(b) != r.Pins[path] {
			return failure(3, "boot-компоненты изменились; защита не снимается")
		}
	}
	return nil
}
func (p *PersistentBackend) readSys(key string) (string, error) {
	b, e := os.ReadFile(p.system("/proc/sys/" + key))
	if e != nil {
		return "", failure(4, "sysctl недоступен")
	}
	v := strings.TrimSpace(string(b))
	if v != "0" && v != "1" {
		return "", failure(2, "неподдержанное значение sysctl")
	}
	return v, nil
}

func (p *PersistentBackend) checkUniformForwarding() error {
	for _, family := range []string{"ipv4", "ipv6"} {
		global := "net/ipv4/ip_forward"
		if family == "ipv6" {
			global = "net/ipv6/conf/all/forwarding"
		}
		value, e := p.readSys(global)
		if e != nil {
			return e
		}
		paths, e := filepath.Glob(p.system("/proc/sys/net/" + family + "/conf/*/forwarding"))
		if e != nil {
			return e
		}
		for _, path := range paths {
			b, e := os.ReadFile(path)
			if e != nil {
				return e
			}
			if strings.TrimSpace(string(b)) != value {
				return failure(2, "раздельные forwarding-настройки требуют отдельного адаптера boot-защиты")
			}
		}
	}
	return nil
}
func (p *PersistentBackend) writeSys(key, value string) error {
	if e := os.WriteFile(p.system("/proc/sys/"+key), []byte(value+"\n"), 0600); e != nil {
		return failure(5, "не удалось изменить sysctl защиты")
	}
	v, e := p.readSys(key)
	if e != nil {
		return e
	}
	if v != value {
		return failure(5, "sysctl защиты не подтверждён")
	}
	return nil
}
func (p *PersistentBackend) fallback() error {
	var result error
	for _, key := range forwardingKeys[:3] {
		if e := p.writeSys(key, "0"); e != nil {
			result = e
		}
	}
	return result
}
func (p *PersistentBackend) releaseFallback(r bootRecord) error {
	// Only after a newly installed owned Hold; never trust a stale ready marker.
	owned, e := p.c.owned()
	if e != nil {
		return e
	}
	if !owned {
		return failure(5, "guard отсутствует; kernel forwarding остаётся закрыт")
	}
	for _, key := range forwardingKeys {
		v, e := p.readSys(key)
		if e != nil {
			return e
		}
		if v != r.Forwarding[key] {
			if e = p.writeSys(key, r.Forwarding[key]); e != nil {
				_ = p.fallback()
				return e
			}
		}
	}
	return nil
}
func (p *PersistentBackend) checkBootFiles(r bootRecord) error {
	return bootConflictError(p.bootConflicts(r, false))
}
func (p *PersistentBackend) EnableBoot(s *state.Store, expected uint64) error {
	return s.WithRecord(func(st state.Record) error {
		if st.Revision != expected || !st.Enabled || st.Pending != nil || st.Active == "" || st.Protection != "active" {
			return failure(3, "boot-защита требует подтверждённое active и актуальную revision")
		}
		if e := p.networkCheck(); e != nil {
			return e
		}
		if e := p.checkUniformForwarding(); e != nil {
			return e
		}
		if _, e := p.c.run([]string{"nft", "-c", "-f", "-"}, p.bootRules()); e != nil {
			return failure(2, "boot guard не прошёл nft syntax check")
		}
		b, e := p.c.run([]string{"uci", "-q", "get", "firewall.@defaults[0].auto_includes"}, nil)
		if e == nil && strings.TrimSpace(string(b)) == "0" {
			return failure(3, "fw4 auto_includes отключены")
		}
		r, e := p.readBoot()
		if e != nil {
			return e
		}
		if r.Phase == "armed" {
			return p.checkBootFiles(r)
		}
		if r.Version == 0 || r.Phase == "disarmed" {
			before, e := ownedSystemRead(p.system("/etc/sysctl.conf"), 1<<20)
			if e != nil {
				return e
			}
			if !utf8.Valid(before) {
				return failure(2, "sysctl.conf должен быть UTF-8")
			}
			if bytes.Contains(before, []byte("# BEGIN WARREN W3")) {
				return failure(3, "найден чужой sysctl marker")
			}
			if _, e = os.Lstat(p.system(bootInclude)); !os.IsNotExist(e) {
				return failure(3, "fw4 include уже существует")
			}
			fi, e := os.Lstat(p.system("/etc/sysctl.conf"))
			if e != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0644 {
				return failure(2, "sysctl.conf должен быть обычным файлом 0644")
			}
			r = bootRecord{Version: 1, Installation: p.binding.Installation, Phase: "preparing", Before: string(before), BeforeMode: 0644, AfterSHA: digest(bootSysctl(before, p.binding.Installation)), GuardSHA: digest(p.bootRules()), Pins: map[string]string{}, Forwarding: map[string]string{}}
			firewall, e := ownedSystemRead(p.system(firewallInit), 1<<20)
			if e != nil {
				return e
			}
			if _, e = patchedFirewall(string(firewall)); e != nil {
				return e
			}
			fi, e = os.Lstat(p.system(firewallInit))
			if e != nil || fi.Mode().Perm() != 0755 {
				return failure(2, "firewall init должен быть обычным файлом 0755")
			}
			r.FirewallBefore = string(firewall)
			for _, path := range bootPins {
				b, e := systemRead(p.system(path), 4<<20)
				if e != nil {
					return e
				}
				r.Pins[path] = digest(b)
			}
			init, e := systemRead(p.system("/etc/init.d/sysctl"), 1<<20)
			if e != nil {
				return e
			}
			if !bytes.Contains(init, []byte("/etc/sysctl.d/*.conf /etc/sysctl.conf")) {
				return failure(2, "неподдержанный порядок загрузки sysctl")
			}
			for _, key := range forwardingKeys {
				v, e := p.readSys(key)
				if e != nil {
					return e
				}
				r.Forwarding[key] = v
			}
			if e = os.Mkdir(p.bootPath(""), 0700); e != nil && !os.IsExist(e) {
				return e
			}
			if e = privateDir(p.bootPath("")); e != nil {
				return e
			}
			if r.Phase == "preparing" {
				if _, e := os.Lstat(p.bootPath("manifest.json")); os.IsNotExist(e) {
					entries, e := os.ReadDir(p.bootPath(""))
					if e != nil {
						return e
					}
					if len(entries) != 0 {
						return failure(3, "неизвестные файлы в boot-каталоге")
					}
				}
			}
			if e = p.saveBoot(r); e != nil {
				return e
			}
		}
		// Recoverable preparing intent is durable before any external file changes.
		if e = bootConflictError(p.bootConflicts(r, true)); e != nil {
			return e
		}
		if issue := ownedBootConflict(p.bootPath("guard.nft"), "boot/guard.nft", 0600, true, r.GuardSHA); issue != nil {
			return bootConflictError([]bootConflict{*issue})
		}

		current, e := ownedSystemRead(p.system("/etc/sysctl.conf"), 2<<20)
		if e != nil {
			return e
		}
		if !bytes.Equal(current, []byte(r.Before)) && digest(current) != r.AfterSHA {
			return failure(3, "sysctl.conf drift; preparing intent сохранён")
		}
		if e = atomicMode(p.system("/etc/sysctl.conf"), bootSysctl([]byte(r.Before), r.Installation), os.FileMode(r.BeforeMode)); e != nil {
			return e
		}
		firewallNow, e := ownedSystemRead(p.system(firewallInit), 2<<20)
		if e != nil {
			return e
		}
		patched, _ := patchedFirewall(r.FirewallBefore)
		if !bytes.Equal(firewallNow, []byte(r.FirewallBefore)) && !bytes.Equal(firewallNow, patched) {
			return failure(3, "firewall init drift")
		}
		if e = atomicMode(p.system(firewallInit), patched, 0755); e != nil {
			return e
		}
		if e = atomicPrivate(p.bootPath("guard.nft"), p.bootRules()); e != nil {
			return e
		}
		if e = os.MkdirAll(filepath.Dir(p.system(bootInclude)), 0755); e != nil {
			return e
		}
		if e = optionalOwned(p.system(bootInclude), bootIncludeBytes()); e != nil {
			return e
		}
		if e = atomicPrivate(p.system(bootInclude), bootIncludeBytes()); e != nil {
			return e
		}
		if e = p.c.command("fw4", "check"); e != nil {
			return e
		}
		if e = p.Hold(); e != nil {
			_ = p.fallback()
			return e
		}
		for _, path := range []string{bootGuardInit, bootCoreInit} {
			if e = p.c.command(p.system(path), "enable"); e != nil {
				return e
			}
		}
		r.Phase = "armed"
		return p.saveBoot(r)
	})
}
func (p *PersistentBackend) disarmBoot() error {
	r, e := p.readBoot()
	if e != nil {
		return e
	}
	if r.Version == 0 || r.Phase == "disarmed" {
		return nil
	}
	// Do not release kernel forwarding over a missing firewall. Recheck here
	// under the stop lock even if the supervisor just observed a healthy fw4.
	return p.firewallIntent(func(_ bool) error {
		present, err := p.firewallPresent()
		if err != nil || !present {
			_ = p.fallback()
			return failure(5, "fw4 не подтверждён, восстановление отложено")
		}
		return p.restoreBootFiles(r)
	})
}

func (p *PersistentBackend) restoreBootFiles(r bootRecord) error {
	// Check all owned files (including modes/types) before restoring any.
	if e := bootConflictError(p.bootConflicts(r, true)); e != nil {
		return e
	}
	if e := atomicMode(p.system("/etc/sysctl.conf"), []byte(r.Before), os.FileMode(r.BeforeMode)); e != nil {
		return e
	}
	if e := atomicMode(p.system(firewallInit), []byte(r.FirewallBefore), 0755); e != nil {
		return e
	}
	if e := os.Remove(p.system(bootInclude)); e != nil && !os.IsNotExist(e) {
		return e
	}
	if e := syncDirectory(filepath.Dir(p.system(bootInclude))); e != nil {
		return e
	}
	// S99 is the only automatic path back to a pending recover after a cut.
	// Keep it enabled through table removal and the final journal fsync.
	if e := p.c.command(p.system(bootGuardInit), "disable"); e != nil {
		return e
	}
	if e := p.releaseFallback(r); e != nil {
		return e
	}
	r.Phase = "disarmed"
	r.CoreDisablePending = true
	return p.saveBoot(r)
}

// FinishRecovery runs under the state writer lock after durable recovery.
// Replaying this step must not touch a now-unmanaged network or restart mihomo.
func (p *PersistentBackend) FinishRecovery() error {
	r, e := p.readBoot()
	if e != nil || !r.CoreDisablePending {
		return e
	}
	if e = p.checkBootPins(r); e != nil {
		return e
	}
	if e = p.c.command(p.system(bootCoreInit), "disable"); e != nil {
		return e
	}
	if e = syncDirectory(p.system("/etc/rc.d")); e != nil {
		return e
	}
	r.CoreDisablePending = false
	return p.saveBoot(r)
}

func (p *PersistentBackend) BootHold(s *state.Store) error {
	return s.WithRecord(func(r state.Record) error {
		if !r.Enabled {
			return nil
		}
		if e := p.Hold(); e != nil {
			_ = p.fallback()
			return e
		}
		return nil
	})
}

func (p *PersistentBackend) fallbackWhileOwned(s *state.Store) error {
	return s.Guarded(func() error {
		snap, e := s.Status()
		if e == nil && !snap.Record.Enabled && snap.Record.Pending == nil && snap.Record.Last != nil && snap.Record.Last.Result == "recovered" {
			return nil
		}
		return p.fallback()
	})
}
