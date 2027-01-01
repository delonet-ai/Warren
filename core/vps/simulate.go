package vps

import (
	"slices"
	"sync"

	"warren/core/routing"
)

// No adapter to physical machines. The journal and observed state belong
// to different objects so the worker can be discarded at a write boundary.
type journal struct {
	RequestID string
	Digest    string
	Completed int
	Pending   bool
}
type ledger struct {
	mu       sync.Mutex
	requests map[string]*journal
}
type simulator struct {
	store *ledger
	facts observations
}

type Event struct {
	Step  int    `json:"step"`
	State string `json:"state"`
}

type Simulation struct {
	Plan   Plan    `json:"plan"`
	State  string  `json:"state"`
	Writes int     `json:"simulated_writes"`
	Events []Event `json:"events"`
}

func (l *ledger) begin(request, hash string) (*journal, error) {
	if !idPattern.MatchString(request) {
		return nil, invalid("Неверный ID запроса.")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.requests == nil {
		l.requests = map[string]*journal{}
	}
	if prev := l.requests[request]; prev != nil {
		if prev.Digest != hash {
			return nil, conflict("ID запроса уже занят другим планом.")
		}
		return prev, nil
	}
	j := &journal{RequestID: request, Digest: hash}
	l.requests[request] = j
	return j, nil
}

// run re-derives the authorized steps from the snapshot. Before any write,
// reconcile the entire read set including prior completed steps. A missing
// pending slot permits one retry only in this complete in-memory snapshot.
func (s simulator) run(inv Inventory, m routing.Model, j *journal, interrupt int, fault string, out *Simulation) error {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	if j == nil || s.store.requests[j.RequestID] != j {
		return conflict("Не найден журнал операции.")
	}
	plan, err := Build(inv, m)
	if err != nil {
		return err
	}
	if j.Digest != plan.Digest {
		return conflict("Состояние изменилось после предпросмотра. Нужен новый план.")
	}
	// All steps lock the simulated store together, so a second request cannot
	// check an empty slot concurrently and create the same resource twice.
	for i, step := range plan.Steps {
		r, exists := s.facts[slot{step.Node, step.Binding}]
		want := step.Effect == "keep" || i < j.Completed
		pending := i == j.Completed && j.Pending
		if exists && (!r.Managed || r.Version != step.Version) || !exists && want || exists && !want && !pending {
			out.State = "needs_reconcile"
			out.Events = append(out.Events, Event{i + 1, "conflict"})
			return nil
		}
	}
	for j.Completed < len(plan.Steps) {
		i := j.Completed
		step := plan.Steps[i]
		key := slot{step.Node, step.Binding}
		emit := func(state string) { out.Events = append(out.Events, Event{i + 1, state}) }
		if step.Effect == "keep" {
			emit("kept")
		} else if _, found := s.facts[key]; found {
			emit("reconciled")
		} else {
			if j.Pending {
				emit("verified_absent")
			}
			j.Pending = true
			emit("intent")
			if interrupt == i+1 && fault == "before-write" {
				emit("interrupted")
				out.State = "interrupted"
				return nil
			}
			s.facts[key] = Resource{Node: step.Node, Binding: step.Binding, Managed: true, Version: step.Version}
			out.Writes++
			if interrupt == i+1 {
				emit("interrupted")
				out.State = "interrupted"
				return nil
			}
			emit("created")
		}
		j.Completed++
		j.Pending = false
	}
	out.State = "simulated_prepared"
	return nil
}

// Simulate replays an explicit synthetic interruption once. It never resumes
// from an untrusted plan read from disk. Step numbers are one-based.
func Simulate(inv Inventory, m routing.Model, fault string, step int) (Simulation, error) {
	plan, err := Build(inv, m)
	if err != nil {
		return Simulation{}, err
	}
	if fault == "" {
		if step != 0 {
			return Simulation{}, invalid("Для номера шага нужен сценарий сбоя.")
		}
	} else if !slices.Contains([]string{"before-write", "after-write", "foreign-owner"}, fault) || step < 1 || step > len(plan.Steps) || plan.Steps[step-1].Effect != "create" {
		return Simulation{}, invalid("Проверьте сценарий сбоя и номер шага создания.")
	}
	facts := observations{}
	for _, r := range inv.Resources {
		facts[slot{r.Node, r.Binding}] = r
	}
	store := &ledger{}
	j, err := store.begin("simulation", plan.Digest)
	if err != nil {
		return Simulation{}, err
	}
	result := Simulation{Plan: plan, Events: []Event{}}
	worker := simulator{store, facts}
	if err = worker.run(inv, m, j, step, fault, &result); err != nil {
		return Simulation{}, err
	}
	if result.State == "interrupted" {
		if fault == "foreign-owner" {
			action := plan.Steps[step-1]
			k := slot{action.Node, action.Binding}
			r := facts[k]
			r.Managed = false
			facts[k] = r
		}
		resumed := simulator{store, facts}
		prior, err := store.begin("simulation", plan.Digest)
		if err != nil {
			return Simulation{}, err
		}
		if err = resumed.run(inv, m, prior, 0, "", &result); err != nil {
			return Simulation{}, err
		}
	}
	return result, nil
}
