package lab

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"warren/core/state"
)

func number(v any, expected uint64) bool {
	s := fmt.Sprint(v)
	n, e := strconv.ParseUint(s, 0, 64)
	return e == nil && n == expected
}
func (p *PersistentBackend) kernelInventory() (rule, route bool, err error) {
	b, e := p.c.run([]string{"ip", "-j", "-4", "rule", "show"}, nil)
	if e != nil {
		return false, false, failure(4, "не удалось прочитать policy routing")
	}
	var rr []map[string]any
	if json.Unmarshal(b, &rr) != nil {
		return false, false, failure(4, "неверный inventory policy rule")
	}
	for _, r := range rr {
		if !number(r["priority"], 11000) {
			continue
		}
		valid := !rule && number(r["table"], 602) && number(r["fwmark"], 0x40000000) && number(r["fwmask"], 0x40000000)
		for _, key := range []string{"src", "dst"} {
			if r[key] != nil && r[key] != "all" {
				valid = false
			}
		}
		for _, key := range []string{"iif", "iifname", "oif", "oifname", "goto", "not", "uidrange", "suppress_prefixlength", "suppress_ifgroup", "ipproto", "sport", "dport", "tos", "l3mdev"} {
			if r[key] != nil {
				valid = false
			}
		}
		if !valid {
			return false, false, failure(3, "policy rule занята или изменилась")
		}
		rule = true
	}
	b, e = p.c.run([]string{"ip", "-N", "-j", "-4", "route", "show", "table", "all"}, nil)
	if e != nil {
		return false, false, failure(4, "не удалось прочитать routing tables")
	}
	var routes []map[string]any
	if json.Unmarshal(b, &routes) != nil {
		return false, false, failure(4, "неверный inventory маршрутов")
	}
	for _, r := range routes {
		if !number(r["table"], 602) {
			continue
		}
		if route || !number(r["type"], 2) || r["dev"] != "lo" || !number(r["protocol"], 186) || r["dst"] != "default" || r["gateway"] != nil || r["nexthops"] != nil {
			return false, false, failure(3, "routing table занята или изменилась")
		}
		route = true
	}
	return rule, route, nil
}
func (p *PersistentBackend) networkCheck() error {
	if p.c.inspect != nil {
		if e := p.c.inspect(p.c.spec); e != nil {
			return e
		}
	} else if e := inspectNative(p.c.spec); e != nil {
		return e
	}
	for _, key := range []string{"flow_offloading", "flow_offloading_hw"} {
		b, _ := p.c.run([]string{"uci", "-q", "get", "firewall.@defaults[0]." + key}, nil)
		if strings.TrimSpace(string(b)) == "1" {
			return failure(3, "W3 runtime требует отключённый flow offload")
		}
	}
	if present, e := p.c.kernelFlowOffload(); e != nil {
		return e
	} else if present {
		return failure(3, "в ядре осталась flowtable; перед применением требуется сверка firewall и очистка offload")
	}
	b, e := p.c.run([]string{"nft", "-j", "list", "tables"}, nil)
	if e != nil {
		return failure(4, "не удалось прочитать nft inventory")
	}
	if strings.Contains(string(b), "PodkopTable") {
		return failure(3, "обнаружен другой interceptor")
	}
	owned, e := p.c.owned()
	if e != nil {
		return e
	}
	rule, route, e := p.kernelInventory()
	if e != nil {
		return e
	}
	if !owned && (rule || route) {
		return failure(3, "policy routing уже занята без подтверждённого guard Warren")
	}
	if present, err := p.firewallPresent(); err != nil || !present {
		return failure(4, "нет подтверждённой таблицы fw4")
	}
	// Validate the entire capture batch (including TProxy) before Hold or
	// journaling an apply. A clean OpenWrt may lack the required kernel module.
	if _, e = p.c.run([]string{"nft", "-c", "-f", "-"}, []byte(rules(p.c.spec, true, owned))); e != nil {
		return failure(4, "ядро не приняло правила перехвата nft/TProxy")
	}
	return nil
}
func (p *PersistentBackend) Check(v state.View) error {
	if _, e := p.config(v); e != nil {
		return e
	}
	if e := p.networkCheck(); e != nil {
		return e
	}
	if _, e := p.engineInstance(); e != nil {
		return e
	}
	if e := p.ensureWork(); e != nil {
		return e
	}
	dir, e := makeCheckDir(p.work)
	if e != nil {
		return e
	}
	defer removeCheckDir(dir)
	// workspace creates a fresh directory, not a pre-existing mkdtemp root.
	home := filepath.Join(dir, "engine")
	if e = p.workspace(v, home); e != nil {
		return e
	}
	b, e := p.c.run([]string{v.EnginePath, "-v"}, nil)
	if e != nil || !strings.Contains(string(b), " "+PatchedEngineVersion+" ") {
		return failure(2, "версия движка не совпала с W3 pin")
	}
	if _, e = p.c.run([]string{v.EnginePath, "-t", "-d", home, "-f", filepath.Join(home, "mihomo.yaml")}, nil); e != nil {
		return failure(2, "кандидат не прошёл изолированную проверку синтаксиса")
	}
	return nil
}
func (p *PersistentBackend) Hold() error {
	e := p.holdNetwork()
	if e != nil {
		if r, re := p.readBoot(); re == nil && r.Version != 0 && r.Phase != "disarmed" {
			_ = p.fallback()
		}
	}
	return e
}
func (p *PersistentBackend) holdNetwork() error {
	if p.c.inspectRecovery != nil {
		if e := p.c.inspectRecovery(p.c.spec); e != nil {
			return e
		}
	} else if e := inspectBoundDevice(p.binding); e != nil {
		return e
	}
	owned, e := p.c.owned()
	if e != nil {
		return e
	}
	if e = p.setCapture(false, owned); e != nil {
		return e
	}
	guard, capture, e := p.c.inspectRules()
	if e != nil || !guard || capture {
		return failure(5, "не подтверждены правила защиты")
	}
	return nil
}
func (p *PersistentBackend) installRouting() error {
	rule, route, e := p.kernelInventory()
	if e != nil {
		return e
	}
	if !route {
		if e = p.c.command("ip", "-4", "route", "add", "local", "0.0.0.0/0", "dev", "lo", "table", RouteTable, "proto", Proto); e != nil {
			return e
		}
	}
	if !rule {
		return p.c.command("ip", "-4", "rule", "add", "priority", Priority, "fwmark", Mark+"/"+Mark, "lookup", RouteTable)
	}
	return nil
}
func (p *PersistentBackend) Disable() error {
	// Hold is installed before stopping the engine/removing routing. Only the
	// coordinator's explicit recover intent may call this method.
	if e := p.Hold(); e != nil {
		return e
	}
	if e := p.stopEngine(); e != nil {
		return e
	}
	rule, route, e := p.kernelInventory()
	if e != nil {
		return e
	}
	if rule {
		if e = p.c.command("ip", "-4", "rule", "del", "priority", Priority, "fwmark", Mark+"/"+Mark, "lookup", RouteTable); e != nil {
			return e
		}
	}
	if route {
		if e = p.c.command("ip", "-4", "route", "del", "local", "0.0.0.0/0", "dev", "lo", "table", RouteTable, "proto", Proto); e != nil {
			return e
		}
	}
	if _, e = p.c.owned(); e != nil {
		return e
	}
	if e = p.disarmBoot(); e != nil {
		return e
	}
	if e = os.Remove(filepath.Join(filepath.Dir(p.work), "launch.json")); e != nil && !os.IsNotExist(e) {
		return e
	}
	return p.c.nft("delete table inet " + Table + "\n")
}

// Publish both DNS bindings in the same transaction. Do not leave the
// extra binding behind during a deliberate hold, recovery or downgrade.
func (p *PersistentBackend) setCapture(active, replace bool) error {
	owned, err := p.c.ownedTable(standbyTable)
	if err != nil {
		if !active {
			if e := p.c.nft(rules(p.c.spec, false, replace)); e != nil {
				return e
			}
		}
		return err
	}
	batch := rules(p.c.spec, active, replace)
	if owned {
		batch += dropStandby
	}
	if active {
		batch += standbyRules(p.c.spec)
	}
	return p.c.nft(batch)
}

func (p *PersistentBackend) releaseStandby(store *state.Store) error {
	return store.Guarded(func() error {
		owned, err := p.c.ownedTable(standbyTable)
		if err != nil || !owned {
			return err
		}
		return p.c.nft(dropStandby)
	})
}
