package lab

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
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
	if group != p.binding.PriorityGroup {
		return failure(2, "неизвестная группа выхода")
	}
	probe := PersistentBackend{binding: Binding{ExpectedIPv4s: p.binding.PriorityIPv4s}}
	return probe.traceVia("1538")
}

func prioritySelection(home, group string) (string, error) {
	b, code, err := unixRequestTimeout(filepath.Join(home, "run/controller.sock"), "GET", priorityAPI, time.Second)
	var choice struct {
		Now string
		All []string
	}
	if err != nil || code != 200 || json.Unmarshal(b, &choice) != nil || !slices.Equal(choice.All, []string{"REJECT", "grp-" + group}) || !slices.Contains(choice.All, choice.Now) {
		return "", failure(5, "не подтверждён состав приоритетного выбора")
	}
	return choice.Now, nil
}

func setPriority(home, group string, allowed bool) error {
	want := "REJECT"
	if allowed {
		want = "grp-" + group
	}
	current, err := prioritySelection(home, group)
	if err != nil || current == want {
		return err
	}
	_, code, err := unixJSON(filepath.Join(home, "run/controller.sock"), "PUT", priorityAPI, bytes.NewReader(pretty(map[string]string{"name": want})), time.Second)
	if err != nil || code != 204 {
		return failure(5, "переключение приоритетной группы не подтверждено")
	}
	current, err = prioritySelection(home, group)
	if err != nil || current != want {
		return failure(5, "состояние группы не совпало с запрошенным")
	}
	return nil
}

func (p *PersistentBackend) refreshPriority(id string) error {
	group := p.binding.PriorityGroup
	x, err := p.engineInstance()
	if err != nil || x == nil || !x.Running || filepath.Base(x.Command[2]) != id {
		return failure(5, "не подтверждён процесс движка")
	}
	ok := p.checkScopedGroup(group) == nil
	y, err := p.engineInstance()
	if err != nil || y == nil || !y.Running || y.PID != x.PID || y.Command[2] != x.Command[2] {
		return failure(5, "движок сменился при проверке приоритетного выхода")
	}
	return setPriority(x.Command[2], group, ok)
}

type priorityResult struct {
	id       string
	pid      int
	sequence uint64
	ok       bool
}

// Keep the supervisor responsive to WAN/engine failure while HTTPS is in flight.
// Never carry a result across a generation change, recovery or engine restart.
func (p *PersistentBackend) supervisePriority(s *state.Store, loop *supervisorState, r state.Record, obs observer, now time.Time) error {
	scoped, e := p.forGeneration(obs.Generation)
	if e != nil {
		_ = p.BootHold(s)
		return e
	}
	p = scoped
	if p.binding.PriorityGroup == "" {
		return nil
	}
	if loop.priority != nil {
		select {
		case result := <-loop.priority:
			loop.priority = nil
			if result.pid != obs.PID || result.sequence != r.Sequence || result.id != obs.Generation {
				loop.nextPriority = time.Time{}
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
				if err = setPriority(x.Command[2], p.binding.PriorityGroup, result.ok); err != nil {
					_ = p.Hold()
					return err
				}
				loop.nextPriority = now.Add(time.Minute)
				return nil
			})
		default:
			return nil
		}
	}
	if now.Before(loop.nextPriority) {
		return nil
	}
	loop.nextPriority = now.Add(time.Minute)
	done := make(chan priorityResult, 1)
	loop.priority = done
	go func() {
		done <- priorityResult{obs.Generation, obs.PID, r.Sequence, p.checkScopedGroup(p.binding.PriorityGroup) == nil}
	}()
	return nil
}
