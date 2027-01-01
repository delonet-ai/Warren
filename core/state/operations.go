package state

import (
	"path/filepath"

	"warren/core/routing"
)

// View is passed only to a trusted platform backend, never serialized to clients.
// EngineHome contains private immutable input; a backend must isolate syntax
// checks and runtime writes from it. CacheRoot survives generation changes.
type View struct {
	Generation
	EngineHome string
	EnginePath string
	CacheRoot  string
	Rejoining  bool   // Reconcile of an already committed generation only.
	RollbackID string // Set only during the post-check of a restored generation.
}

// Backend owns actual network/process changes. No native backend is selected by
// the filesystem CLI: metadata transitions are not evidence of a working route.
type Backend interface {
	Check(View) error
	Hold() error
	Activate(View) error
	Probe(View) error
	Disable() error
}

// A boot supervisor must remain restartable until the recovered record is
// durable. Platforms without an autostart mechanism need no finalizer.
type recoveryFinalizer interface {
	FinishRecovery() error
}
type Coordinator struct {
	store   *Store
	backend Backend
	cut     func(string)
}

func NewCoordinator(store *Store, backend Backend) *Coordinator {
	return &Coordinator{store: store, backend: backend}
}
func (c *Coordinator) checkpoint(phase string) {
	if c.cut != nil {
		c.cut(phase)
	}
}
func (c *Coordinator) view(id, owner string) (View, error) {
	m, e := c.store.generation(id, owner)
	return View{Generation: public(m), EngineHome: filepath.Join(c.store.root, "generations", id, "engine"), EnginePath: filepath.Join(c.store.root, "objects", m.EngineSHA256, "mihomo"), CacheRoot: filepath.Join(c.store.root, "cache")}, e
}
func (c *Coordinator) persist(r *Record, phase string) error {
	if phase != "" {
		r.Pending.Phase = phase
	}
	if e := c.store.save(r); e != nil {
		if routing.ExitCode(e) == 5 {
			_ = c.backend.Hold()
		}
		return e
	}
	c.checkpoint(phase)
	return nil
}
func (c *Coordinator) Apply(expected uint64) error { return c.apply(expected, 0, "") }

// ApplyInitial checks the wizard's snapshot inside the existing writer lock.
func (c *Coordinator) ApplyInitial(seq uint64) error {
	if seq == 0 {
		return fault(3, "нет версии первого запуска")
	}
	return c.apply(1, seq, "")
}

// ApplyReviewed binds an activation to exactly the reviewed candidate.
func (c *Coordinator) ApplyReviewed(expected, seq uint64, id string) error {
	if seq == 0 || !idPattern.MatchString(id) {
		return fault(3, "нет подтверждённого профиля")
	}
	return c.apply(expected, seq, id)
}
func (c *Coordinator) apply(expected, initialSeq uint64, reviewed string) error {
	if c.backend == nil {
		return fault(4, "платформенный backend не подключён")
	}
	return c.store.locked(func() error {
		r, e := c.store.read()
		if e != nil {
			return e
		}
		if reviewed != "" && (r.Desired != reviewed || r.Sequence != initialSeq) {
			return fault(3, "изменилось поколение")
		}
		if reviewed == "" && initialSeq != 0 && (r.Sequence != initialSeq || r.Active != "" || r.Previous != "" || r.Enabled || r.Last != nil || r.Protection != "disabled") {
			return fault(3, "план первого запуска изменился")
		}
		if r.Revision != expected || r.Pending != nil || r.Desired == "" {
			return fault(3, "устаревшая revision или нужно восстановление журнала")
		}
		target, e := c.view(r.Desired, r.Installation)
		if e != nil {
			return e
		}
		if target.Revision != r.Revision {
			return fault(3, "поколение не соответствует desired revision")
		}
		if r.Enabled && r.Protection == "active" && r.Active == r.Desired {
			if e = c.backend.Probe(target); e == nil {
				return nil
			}
			return c.degrade(&r, "")
		}
		if e = c.backend.Check(target); e != nil {
			return fault(4, "кандидат не прошёл платформенную проверку")
		}
		id, e := nonce()
		if e != nil {
			return e
		}
		r.Enabled = true
		r.Protection = "unknown"
		r.Pending = &Journal{ID: id, Kind: "apply", Target: r.Desired, Base: r.Active, Phase: "prepared"}
		if e = c.persist(&r, "prepared"); e != nil {
			return e
		}
		if e = c.backend.Hold(); e != nil {
			return c.degrade(&r, id)
		}
		r.Protection = "hold"
		if e = c.persist(&r, "guarded"); e != nil {
			return e
		}
		if e = c.persist(&r, "switching"); e != nil {
			return e
		}
		if e = c.backend.Activate(target); e != nil {
			return c.rollback(&r)
		}
		c.checkpoint("activated")
		if e = c.persist(&r, "verifying"); e != nil {
			return c.rollback(&r)
		}
		if e = c.backend.Probe(target); e != nil {
			return c.rollback(&r)
		}
		c.checkpoint("checked")
		if r.Active != r.Desired {
			r.Previous = r.Active
		}
		r.Active = r.Desired
		r.Protection = "active"
		r.Pending = nil
		r.Last = &Outcome{id, "committed"}
		if e = c.store.save(&r); e != nil {
			_ = c.backend.Hold()
			return fault(5, "фиксация поколения не подтверждена; требуется reconcile")
		}
		c.checkpoint("committed")
		return nil
	})
}
func (c *Coordinator) degrade(r *Record, id string) error {
	if id == "" {
		var e error
		id, e = nonce()
		if e != nil {
			return e
		}
	}
	r.Enabled = true
	r.Protection = "unknown"
	if e := c.backend.Hold(); e == nil {
		r.Protection = "hold"
	}
	r.Pending = nil
	r.Last = &Outcome{id, "degraded"}
	if e := c.store.save(r); e != nil {
		return e
	}
	return fault(5, "восстановление не подтверждено; прямой выход не разрешён автоматически")
}
func (c *Coordinator) rollback(r *Record) error {
	id := r.Pending.ID
	base := r.Pending.Base
	if e := c.backend.Hold(); e != nil {
		return c.degrade(r, id)
	}
	r.Protection = "hold"
	if e := c.persist(r, "rolling_back"); e != nil {
		return e
	}
	if base == "" {
		return c.degrade(r, id)
	}
	previous, e := c.view(base, r.Installation)
	if e != nil {
		return c.degrade(r, id)
	}
	if e = c.backend.Check(previous); e != nil {
		return c.degrade(r, id)
	}
	if e = c.backend.Activate(previous); e != nil {
		return c.degrade(r, id)
	}
	c.checkpoint("previous_activated")
	previous.RollbackID = id
	if e = c.backend.Probe(previous); e != nil {
		return c.degrade(r, id)
	}
	r.Pending = nil
	r.Protection = "active"
	r.Last = &Outcome{id, "rolled_back"}
	if e = c.store.save(r); e != nil {
		_ = c.backend.Hold()
		return fault(5, "фиксация отката не подтверждена")
	}
	return fault(4, "кандидат не применён; предыдущий маршрут восстановлен")
}
func (c *Coordinator) Reconcile() error {
	return c.reconcile("")
}

// ResumeRecovery never activates a route on a stale supervisor observation.
// In particular, WAN admission may have been skipped for this STOP intent.
func (c *Coordinator) ResumeRecovery(id string) error {
	if !idPattern.MatchString(id) {
		return fault(2, "неверный идентификатор восстановления")
	}
	return c.reconcile(id)
}

func (c *Coordinator) reconcile(recoveryID string) error {
	if c.backend == nil {
		return fault(4, "платформенный backend не подключён")
	}
	return c.store.locked(func() error {
		r, e := c.store.read()
		if e != nil {
			if recoveryID != "" {
				return e
			}
			_ = c.backend.Hold()
			return fault(5, "состояние повреждено; автоматическое снятие защиты запрещено")
		}
		if recoveryID != "" {
			pending := r.Pending != nil && r.Pending.Kind == "recover" && r.Pending.ID == recoveryID
			done := !r.Enabled && r.Last != nil && r.Last.Result == "recovered" && r.Last.ID == recoveryID
			if !pending && !done {
				return fault(3, "операция восстановления изменилась")
			}
		}
		if r.Pending != nil && r.Pending.Kind == "recover" {
			return c.disable(&r)
		}
		if !r.Enabled {
			if r.Last != nil && r.Last.Result == "recovered" {
				// A previous writer may have died between rename and fsync.
				if e = syncDir(c.store.root); e != nil {
					return fault(5, "фиксация восстановления не подтверждена")
				}
				return c.finishRecovery()
			}
			return nil
		}
		if e = c.backend.Hold(); e != nil {
			return c.degrade(&r, "")
		}
		r.Protection = "hold"
		if r.Pending != nil {
			e = c.rollback(&r)
			// A recovered interrupted operation is successful reconciliation, while
			// its recorded outcome remains rolled_back (never committed target).
			if fresh, readErr := c.store.read(); readErr == nil && e != nil && routing.ExitCode(e) == 4 && fresh.Pending == nil && fresh.Last != nil && fresh.Last.Result == "rolled_back" {
				return nil
			}
			return e
		}
		if r.Active == "" {
			return c.degrade(&r, "")
		}
		active, e := c.view(r.Active, r.Installation)
		if e != nil {
			return c.degrade(&r, "")
		}
		if e = c.backend.Check(active); e != nil {
			return c.degrade(&r, "")
		}
		if e = c.backend.Activate(active); e != nil {
			return c.degrade(&r, "")
		}
		active.Rejoining = true
		if e = c.backend.Probe(active); e != nil {
			return c.degrade(&r, "")
		}
		r.Protection = "active"
		if e = c.store.save(&r); e != nil {
			_ = c.backend.Hold()
			return e
		}
		return nil
	})
}
func (c *Coordinator) Recover(expected uint64) error {
	if c.backend == nil {
		return fault(4, "платформенный backend не подключён")
	}
	return c.store.locked(func() error {
		r, e := c.store.read()
		if e != nil {
			return e
		}
		if r.Revision != expected {
			return fault(3, "устаревшая revision")
		}
		if r.Pending != nil && r.Pending.Kind == "recover" {
			return c.disable(&r)
		}
		id, e := nonce()
		if e != nil {
			return e
		}
		r.Enabled = true
		r.Protection = "unknown"
		r.Pending = &Journal{ID: id, Kind: "recover", Phase: "recovering"}
		if e = c.persist(&r, "recovering"); e != nil {
			return e
		}
		return c.disable(&r)
	})
}
func (c *Coordinator) disable(r *Record) error {
	id := r.Pending.ID
	if e := c.backend.Disable(); e != nil {
		return fault(5, "явное восстановление не закончено; журнал сохранён")
	}
	c.checkpoint("disabled")
	r.Enabled = false
	r.Protection = "disabled"
	r.Pending = nil
	r.Last = &Outcome{id, "recovered"}
	if e := c.store.save(r); e != nil {
		return fault(5, "фиксация явного восстановления не подтверждена")
	}
	return c.finishRecovery()
}

func (c *Coordinator) finishRecovery() error {
	if b, ok := c.backend.(recoveryFinalizer); ok {
		if e := b.FinishRecovery(); e != nil {
			return fault(5, "маршрутизация отключена, требуется завершить отключение автозапуска")
		}
	}
	return nil
}
