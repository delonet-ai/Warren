package lab

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"time"

	"warren/core/routing"
	"warren/core/state"
)

const priorityAPI = "/proxies/" + routing.PriorityGate

// The dedicated listener bypasses the selector so the priority path can be
// tested while all client traffic for that group is still blocked.
func (p *PersistentBackend) CheckGroup(group string) error {
	scoped, e := p.runningPolicy()
	if e != nil {
		return e
	}
	return scoped.checkScopedGroup(group)
}
func (p *PersistentBackend) checkScopedGroup(group string) error {
	if group == "" || group == p.binding.ProbeGroup {
		return p.httpProbe()
	}
	for _, g := range p.gates() {
		if g.id == group {
			return g.probe()
		}
	}
	return failure(2, "неизвестная группа выхода")
}

type groupGate struct {
	vpn      *routing.ViVPNPolicy
	id, name string
	port     int
	ips      []string
	geo      *routing.GeoPolicy
	ports    map[string]int
}

func (p *PersistentBackend) gates() []groupGate {
	b := p.binding
	var out []groupGate
	if b.PriorityGroup != "" {
		out = append(out, groupGate{id: b.PriorityGroup, name: routing.PriorityGate, port: 1538, ips: b.PriorityIPv4s})
	}
	for i, id := range customIDs(b, p.settings) {
		for _, v := range p.settings {
			if v.ID == id {
				if id == b.ProbeGroup {
					ips, _ := b.expectedExits()
					out = append(out, groupGate{id: id, name: routing.GateName(id, b.PriorityGroup), port: 1537, ips: ips})
					continue
				}
				out = append(out, groupGate{id: id, name: routing.GateName(id, b.PriorityGroup), port: routing.FirstCustomProbe + i, vpn: v.ViVPN, ips: v.Allowed})
			}
		}
	}
	ports := routing.GeoPorts(p.settings)
	for i := range out {
		for _, cfg := range p.settings {
			if cfg.ID == out[i].id && cfg.Geo != nil {
				out[i].geo = cfg.Geo
				out[i].ports = ports
			}
		}
	}
	return out
}
func (g groupGate) probe() error {
	if g.vpn != nil {
		return checkViVPN(g.vpn)
	}
	if g.geo != nil {
		probe := geoState{samples: g.scanGeo()}
		if probe.choose(g, time.Now()).Exit == "" {
			return failure(4, "нет разрешённого выхода")
		}
		return nil
	}
	probe := PersistentBackend{binding: Binding{ExpectedIPv4s: g.ips}}
	return probe.traceVia(strconv.Itoa(g.port))
}

func prioritySelection(home, group string) (string, error) {
	return (groupGate{id: group, name: routing.PriorityGate}).selection(home)
}
func (g groupGate) validChoice(choice proxyChoice) bool {
	return slices.Equal(choice.All, []string{"REJECT", "grp-" + g.id}) && slices.Contains(choice.All, choice.Now)
}
func (g groupGate) selection(home string) (string, error) {
	b, code, err := unixRequestTimeout(filepath.Join(home, "run/controller.sock"), "GET", "/proxies/"+g.name, time.Second)
	var choice proxyChoice
	if err != nil || code != 200 || json.Unmarshal(b, &choice) != nil || !g.validChoice(choice) {
		return "", failure(5, "не подтверждён состав селектора группы")
	}
	return choice.Now, nil
}

func setPriority(home, group string, allowed bool) error {
	return (groupGate{id: group, name: routing.PriorityGate}).set(home, allowed)
}
func (g groupGate) set(home string, allowed bool) error {
	want := "REJECT"
	if allowed {
		want = "grp-" + g.id
	}
	current, err := g.selection(home)
	if err != nil {
		return err
	}
	if current == "REJECT" {
		// Catch late trackers from dials already in flight at the previous check.
		if err = g.revoke(home); err != nil || !allowed {
			return err
		}
	} else if current == want {
		return nil
	}
	_, code, err := unixJSON(filepath.Join(home, "run/controller.sock"), "PUT", "/proxies/"+g.name, bytes.NewReader(pretty(map[string]string{"name": want})), time.Second)
	if err != nil || code != 204 {
		return failure(5, "переключение группы не подтверждено")
	}
	current, err = g.selection(home)
	if err != nil || current != want {
		return failure(5, "состояние группы не совпало с запрошенным")
	}
	if !allowed {
		return g.revoke(home)
	}
	return nil
}

var trackerID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Only the client selector identifies revocable sessions. The recovery probe
// shares the downstream group. Never delete the entire connections collection.
func (g groupGate) sessions(socket string, deadline time.Time) ([]string, error) {
	left := time.Until(deadline)
	if left <= 0 {
		return nil, failure(5, "истекло время отзыва соединений группы")
	}
	b, code, err := unixJSONLimit(socket, "GET", "/connections", nil, left, 4<<20)
	var snapshot struct{ Connections json.RawMessage }
	var sessions []struct {
		ID     string
		Chains []string
	}
	// Mihomo serializes an empty tracker slice as null. Reject missing data.
	if err != nil || code != 200 || json.Unmarshal(b, &snapshot) != nil || json.Unmarshal(snapshot.Connections, &sessions) != nil {
		return nil, failure(5, "не подтверждён список соединений группы")
	}
	var ids []string
	for _, session := range sessions {
		if len(session.Chains) == 0 {
			return nil, failure(5, "неизвестный маршрут соединения")
		}
		if slices.Contains(session.Chains, g.name) {
			if !trackerID.MatchString(session.ID) {
				return nil, failure(5, "неверный идентификатор соединения группы")
			}
			ids = append(ids, session.ID)
		}
	}
	return ids, nil
}

func revokePriority(home string) error { return (groupGate{name: routing.PriorityGate}).revoke(home) }
func (g groupGate) revoke(home string) error {
	socket := filepath.Join(home, "run/controller.sock")
	deadline := time.Now().Add(2 * time.Second)
	ids, err := g.sessions(socket, deadline)
	if err != nil || len(ids) == 0 {
		return err
	}
	for _, id := range ids {
		left := time.Until(deadline)
		if left <= 0 {
			return failure(5, "истекло время отзыва соединений группы")
		}
		_, code, e := unixRequestTimeout(socket, "DELETE", "/connections/"+id, left)
		if e != nil || code != 204 {
			return failure(5, "отзыв соединения AItools не подтверждён")
		}
	}
	ids, err = g.sessions(socket, deadline)
	if err != nil || len(ids) != 0 {
		return failure(5, "не подтверждено закрытие соединений группы")
	}
	return nil
}

func (p *PersistentBackend) refreshPriority(id string, closeAll bool) error {
	gates := p.gates()
	if len(gates) == 0 {
		return nil
	}
	x, err := p.engineInstance()
	if err != nil || x == nil || !x.Running || filepath.Base(x.Command[2]) != id {
		return failure(5, "не подтверждён процесс движка")
	}
	// Probe independently but serialize selector writes and tracker deletion.
	type result struct {
		gate groupGate
		ok   bool
	}
	done := make(chan result, len(gates))
	for _, g := range gates {
		if closeAll || g.geo != nil {
			// A fresh supervisor must verify and pin this path before opening.
			done <- result{g, false}
			continue
		}
		go func() { done <- result{g, g.probe() == nil} }()
	}
	for range gates {
		r := <-done
		y, err := p.engineInstance()
		if err != nil || y == nil || !y.Running || y.PID != x.PID || y.Command[2] != x.Command[2] {
			return failure(5, "движок сменился при проверке приоритетного выхода")
		}
		if err := r.gate.set(x.Command[2], r.ok); err != nil {
			return err
		}
	}
	return nil
}

type priorityResult struct {
	id       string
	pid      int
	sequence uint64
	ok       bool
}

// An in-flight HTTPS check may outlive a WAN outage even with the same PID.
// Drain its buffered reply before starting another check.
func (loop *supervisorState) invalidatePriority() {
	loop.gateLoop.invalidate()
	for _, sub := range loop.extra {
		sub.invalidate()
	}
}
func (loop *gateLoop) invalidate() {
	loop.geo.discard("reset")
	loop.geo = nil
	loop.discardPriority = loop.priority != nil
	loop.priorityRetry = 0
	loop.nextPriority = time.Time{}
}

// Keep the dedicated probe available while the client selector rejects traffic.
// Back off during sustained outages without delaying the first retry by a minute.
func (loop *gateLoop) schedulePriority(now time.Time, allowed bool) {
	if allowed {
		loop.priorityRetry = 0
		loop.nextPriority = now.Add(20 * time.Second)
		return
	}
	loop.priorityRetry = min(10*time.Second, max(2*time.Second, 2*loop.priorityRetry))
	loop.nextPriority = now.Add(loop.priorityRetry)
}

// Keep the supervisor responsive to WAN/engine failure while HTTPS is in flight.
// Never carry a result across a generation change, recovery or engine restart.
func (p *PersistentBackend) supervisePriority(s *state.Store, loop *supervisorState, r state.Record, obs observer, now time.Time) error {
	scoped, e := p.forGeneration(obs.Generation)
	if e != nil {
		_ = p.BootHold(s)
		return e
	}
	if loop.extra == nil || loop.extraGeneration != obs.Generation {
		for _, old := range loop.extra {
			old.invalidate()
		}
		loop.extra = map[string]*gateLoop{}
		loop.extraGeneration = obs.Generation
	}
	for _, g := range scoped.gates() {
		sub := &loop.gateLoop
		if g.name != routing.PriorityGate {
			if loop.extra[g.id] == nil {
				loop.extra[g.id] = &gateLoop{}
			}
			sub = loop.extra[g.id]
		}
		if g.geo != nil {
			if err := scoped.superviseGeo(s, sub, g, r, obs, now); err != nil {
				return err
			}
			continue
		}
		if err := scoped.superviseGate(s, sub, g, r, obs, now); err != nil {
			return err
		}
	}
	return nil
}
func (p *PersistentBackend) superviseGate(s *state.Store, loop *gateLoop, g groupGate, r state.Record, obs observer, now time.Time) error {
	if loop.priority != nil {
		select {
		case result := <-loop.priority:
			loop.priority = nil
			if loop.discardPriority || result.pid != obs.PID || result.sequence != r.Sequence || result.id != obs.Generation {
				loop.invalidate()
				return nil
			}
			loop.nextPriority = time.Time{}
			return s.WithRecord(func(fresh state.Record) error {
				if fresh.Pending != nil || !fresh.Enabled || fresh.Active != result.id || fresh.Sequence != result.sequence {
					return nil
				}
				x, err := p.engineInstance()
				if err != nil || x == nil || !x.Running || x.PID != result.pid || filepath.Base(x.Command[2]) != result.id {
					return nil
				}
				if err = g.set(x.Command[2], result.ok); err != nil {
					_ = p.Hold()
					return err
				}
				loop.schedulePriority(now, result.ok)
				if g.vpn != nil {
					loop.nextPriority = now.Add(2 * time.Second)
				}
				return nil
			})
		default:
			return nil
		}
	}
	if now.Before(loop.nextPriority) {
		return nil
	}
	done := make(chan priorityResult, 1)
	loop.priority = done
	go func() {
		done <- priorityResult{obs.Generation, obs.PID, r.Sequence, g.probe() == nil}
	}()
	return nil
}
