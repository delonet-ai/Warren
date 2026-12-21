package lab

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"warren/core/routing"
	"warren/core/state"
)

type observer struct {
	Generation string
	PID        int
	WAN        bool
	Firewall   bool
	Healthy    bool
	Capture    bool
	Guard      bool
}

// Share a separate short-lived lock with init's stop wrapper. The state lock is
// held by the caller when this may trigger a repair, never by the shell wrapper.
func (p *PersistentBackend) firewallIntent(fn func(bool) error) error {
	if e := p.ensureWork(); e != nil {
		return e
	}
	base := filepath.Dir(p.work)
	f, e := os.OpenFile(filepath.Join(base, "firewall-stop.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
		return failure(2, "неверный firewall intent lock")
	}
	if owner, ok := st.Sys().(*syscall.Stat_t); !ok || owner.Uid != uint32(os.Geteuid()) {
		return failure(2, "чужой firewall intent lock")
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		return failure(3, "firewall stop ещё выполняется")
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_, e = os.Lstat(filepath.Join(base, "firewall.stopped"))
	if e != nil && !os.IsNotExist(e) {
		return e
	}
	return fn(e == nil)
}

func (p *PersistentBackend) firewallPresent() (bool, error) {
	b, e := p.c.run([]string{"nft", "-j", "list", "tables"}, nil)
	if e != nil {
		return false, e
	}
	var tables struct {
		NFTables []struct {
			Table *struct{ Family, Name string } `json:"table"`
		} `json:"nftables"`
	}
	if json.Unmarshal(b, &tables) != nil {
		return false, failure(4, "неверный nft tables inventory")
	}
	for _, entry := range tables.NFTables {
		if entry.Table != nil && entry.Table.Family == "inet" && entry.Table.Name == "fw4" {
			return true, nil
		}
	}
	return false, nil
}

func (p *PersistentBackend) observe(r state.Record) (observer, error) {
	var result observer
	b, e := p.c.run([]string{"ubus", "call", "network.interface.wan", "status"}, nil)
	if e != nil {
		return result, failure(4, "WAN inventory недоступен")
	}
	var wan struct {
		Up bool `json:"up"`
	}
	if json.Unmarshal(b, &wan) != nil {
		return result, failure(4, "неверный WAN inventory")
	}
	result.WAN = wan.Up
	result.Firewall, e = p.firewallPresent()
	if e != nil {
		return result, e
	}
	owned, e := p.c.owned()
	if e != nil {
		return result, e
	}
	if !owned {
		return result, nil
	}
	result.Guard, result.Capture, e = p.c.inspectRules()
	if e != nil || !result.Capture {
		return result, e
	}
	rule, route, e := p.kernelInventory()
	if e != nil {
		return result, e
	}
	if !rule || !route {
		return result, nil
	}
	x, e := p.engineInstance()
	if e != nil {
		return result, e
	}
	if x == nil || !x.Running {
		return result, nil
	}
	result.Generation = filepath.Base(x.Command[2])
	result.PID = x.PID
	if result.Generation != r.Active {
		return result, nil
	}
	if p.ready != nil {
		result.Healthy = p.ready(state.View{Generation: state.Generation{ID: r.Active}})
	} else {
		result.Healthy = controllerReady(x.Command[2], PatchedEngineVersion)
	}
	if result.Healthy {
		result.Healthy = p.cacheLinked(r.Active) == nil && p.dnsProbe(state.View{Generation: state.Generation{ID: r.Active}}, false) == nil
	}
	return result, nil
}

func StartPersistentSupervisor() error {
	c := &Controller{runner: Native{}}
	return c.command(bootCoreInit, "start")
}

type supervisorState struct {
	priority     <-chan priorityResult
	nextPriority time.Time
	initialized  bool
	generation   string
	pid          int
	down         bool
	next         time.Time
	delay        time.Duration
}

func (s *supervisorState) failed(now time.Time) {
	if s.delay == 0 {
		s.delay = 2 * time.Second
	} else {
		s.delay *= 2
		if s.delay > 30*time.Second {
			s.delay = 30 * time.Second
		}
	}
	s.next = now.Add(s.delay)
}
func (p *PersistentBackend) networkDown(store *state.Store, loop *supervisorState, now time.Time, firewall bool) error {
	var e error
	if !loop.down {
		if e = p.BootHold(store); e != nil {
			return e
		}
		if e = p.fallbackWhileOwned(store); e != nil {
			return e
		}
	}
	loop.down = true
	loop.initialized = false
	if !firewall {
		// A failed boot may leave fw4.state without an actual ruleset. Repair
		// only when stop was not requested and the stock service is enabled.
		e = store.WithRecord(func(fresh state.Record) error {
			if !fresh.Enabled {
				return nil
			}
			return p.firewallIntent(func(stopped bool) error {
				if stopped {
					return nil
				}
				if e := p.c.command(p.system(firewallInit), "enabled"); e != nil {
					return e
				}
				if e := p.Hold(); e != nil {
					return e
				}
				if e := p.fallback(); e != nil {
					return e
				}
				return p.c.command("fw4", "restart")
			})
		})
		if e != nil && routing.ExitCode(e) != 3 {
			loop.failed(now)
		}
		return e
	}
	return nil
}

func (p *PersistentBackend) superviseStep(store *state.Store, loop *supervisorState, now time.Time) error {
	boot, e := p.readBoot()
	if e != nil {
		_ = p.fallbackWhileOwned(store)
		return e
	}
	if boot.Version == 0 {
		*loop = supervisorState{}
		return nil
	}
	snap, e := store.Status()
	if e != nil {
		if boot.Phase != "disarmed" {
			// WithRecord cannot acquire a usable record on corruption. Recheck
			// under the writer lock before touching a possibly recovered system.
			_ = store.Guarded(func() error {
				if _, readErr := store.Status(); readErr == nil {
					return nil
				}
				_ = p.Hold()
				return p.fallback()
			})
		}
		return e
	}
	r := snap.Record
	if r.Installation != p.binding.Installation {
		return failure(3, "журнал принадлежит другой установке")
	}
	recovering := r.Pending != nil && r.Pending.Kind == "recover"
	cleanup := boot.CoreDisablePending && !r.Enabled && r.Last != nil && r.Last.Result == "recovered"
	if boot.Phase == "disarmed" && !recovering && !cleanup {
		*loop = supervisorState{}
		return nil
	}
	if now.Before(loop.next) {
		return nil
	}
	if recovering || cleanup {
		// STOP is local. It needs neither WAN inventory nor engine readiness.
		// During rollback of boot files the installed and original versions
		// may coexist, so use Disable's restoring checks, not checkBootFiles.
		if recovering && boot.Phase != "disarmed" {
			present, err := p.firewallPresent()
			if err != nil {
				_ = p.BootHold(store)
				loop.failed(now)
				return err
			}
			if !present {
				if err := bootConflictError(p.bootConflicts(boot, true)); err != nil {
					_ = p.BootHold(store)
					_ = p.fallbackWhileOwned(store)
					loop.failed(now)
					return err
				}
				return p.networkDown(store, loop, now, false)
			}
		}
		var id string
		if recovering {
			id = r.Pending.ID
		} else {
			id = r.Last.ID
		}
		e = state.NewCoordinator(store, p).ResumeRecovery(id)
		if e != nil {
			loop.failed(now)
		} else {
			*loop = supervisorState{}
		}
		return e
	}
	if !r.Enabled {
		_ = p.fallbackWhileOwned(store)
		return failure(5, "boot policy и журнал не согласованы")
	}
	if boot.Phase == "preparing" {
		if e = p.EnableBoot(store, r.Revision); e != nil {
			loop.failed(now)
			return e
		}
		boot, e = p.readBoot()
		if e != nil {
			return e
		}
	}
	if e = p.checkBootFiles(boot); e != nil {
		_ = p.BootHold(store)
		_ = p.fallbackWhileOwned(store)
		loop.failed(now)
		return e
	}
	obs, e := p.observe(r)
	if e != nil {
		_ = p.BootHold(store)
		loop.failed(now)
		return e
	}
	if !obs.WAN || !obs.Firewall {
		if !obs.Guard || obs.Capture {
			loop.down = false
		}
		return p.networkDown(store, loop, now, obs.Firewall)
	}
	if e = p.firewallIntent(func(stopped bool) error {
		if stopped {
			return os.Remove(filepath.Join(filepath.Dir(p.work), "firewall.stopped"))
		}
		return nil
	}); e != nil {
		return e
	}
	pidChanged := obs.Generation == loop.generation && obs.PID != loop.pid
	needs := !loop.initialized || loop.down || r.Pending != nil || r.Protection != "active" || !obs.Healthy || pidChanged && !p.verifiedRollback(r, obs)
	if !needs {
		loop.generation = obs.Generation
		loop.pid = obs.PID
		return p.supervisePriority(store, loop, r, obs, now)
	}
	e = p.prepareReconcile(store, boot, r)
	if e != nil {
		if routing.ExitCode(e) != 3 {
			loop.failed(now)
		}
		return e
	}
	e = state.NewCoordinator(store, p).Reconcile()
	if e != nil {
		if routing.ExitCode(e) != 3 {
			loop.failed(now)
		}
		return e
	}
	fresh, e := store.Status()
	if e != nil {
		return e
	}
	obs, e = p.observe(fresh.Record)
	if e != nil {
		return e
	}
	loop.initialized = obs.Healthy
	loop.down = false
	loop.generation = obs.Generation
	loop.pid = obs.PID
	loop.delay = 0
	loop.next = time.Time{}
	return nil
}

// A writer can finish between an unhealthy observation and the lock.
// Never put its newly verified capture back on hold from a stale snapshot.
func (p *PersistentBackend) prepareReconcile(store *state.Store, boot bootRecord, observed state.Record) error {
	return store.WithRecord(func(fresh state.Record) error {
		if !fresh.Enabled || fresh.Sequence != observed.Sequence || fresh.Installation != observed.Installation {
			return failure(3, "состояние изменилось во время проверки, нужен новый опрос")
		}
		if err := p.Hold(); err != nil {
			return err
		}
		return p.releaseFallback(boot)
	})
}

// Supervise does not write a journal on healthy probes. Reconciliation is
// triggered by startup, interrupted intent, missing capture, PID/API or WAN drift.
// Errors are retried with a bounded backoff; they never authorize Disable.
func (p *PersistentBackend) Supervise(ctx context.Context, store *state.Store) error {
	if e := p.ensureWork(); e != nil {
		return e
	}
	f, e := os.OpenFile(filepath.Join(filepath.Dir(p.work), "supervisor.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
		return failure(2, "неверный supervisor lock")
	}
	if owner, ok := st.Sys().(*syscall.Stat_t); !ok || owner.Uid != uint32(os.Geteuid()) {
		return failure(2, "чужой supervisor lock")
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		return failure(3, "supervisor уже запущен")
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	var loop supervisorState
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		_ = p.superviseStep(store, &loop, time.Now())
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
