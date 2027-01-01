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
	QoSTable   bool
	Healthy    bool
	DNS        *bool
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
	fw, _, err := p.firewallTables()
	return fw, err
}

func (p *PersistentBackend) firewallTables() (fw, qos bool, err error) {
	b, e := p.c.run([]string{"nft", "-j", "list", "tables"}, nil)
	if e != nil {
		return false, false, e
	}
	var tables struct {
		NFTables []struct {
			Table *struct{ Family, Name string } `json:"table"`
		} `json:"nftables"`
	}
	if json.Unmarshal(b, &tables) != nil {
		return false, false, failure(4, "неверный nft tables inventory")
	}
	for _, entry := range tables.NFTables {
		if entry.Table != nil && entry.Table.Family == "inet" {
			fw = fw || entry.Table.Name == "fw4"
			qos = qos || entry.Table.Name == "warren_qos"
		}
	}
	return fw, qos, nil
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
	result.Firewall, result.QoSTable, e = p.firewallTables()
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
	return p.observeRuntime(r, result)
}

// Check routing and the running engine separately from nft capture. A guard
// installed by fw4 can be valid while the capture chains are temporarily absent.
func (p *PersistentBackend) observeRuntime(r state.Record, result observer) (observer, error) {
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
		result.Healthy = p.cacheLinked(r.Active) == nil
		if result.Healthy {
			ready := p.dnsProbe(state.View{Generation: state.Generation{ID: r.Active}}, false) == nil
			result.DNS = &ready
			result.Healthy = ready
		}
	}
	return result, nil
}

func StartPersistentSupervisor() error {
	c := &Controller{runner: Native{}}
	return c.command(bootCoreInit, "start")
}

type gateLoop struct {
	geo             *geoState
	priority        <-chan priorityResult
	nextPriority    time.Time
	priorityRetry   time.Duration
	discardPriority bool
}
type supervisorState struct {
	repairAWG  chan<- bool
	checkedQoS bool
	nextQoS    time.Time
	gateLoop
	extra           map[string]*gateLoop
	extraGeneration string
	initialized     bool
	generation      string
	pid             int
	down            bool
	next            time.Time
	delay           time.Duration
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
	loop.discardGrants("network")
	loop.invalidatePriority()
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
		loop.invalidatePriority()
		*loop = supervisorState{repairAWG: loop.repairAWG}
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
		loop.invalidatePriority()
		*loop = supervisorState{repairAWG: loop.repairAWG}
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
			loop.invalidatePriority()
			*loop = supervisorState{repairAWG: loop.repairAWG}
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
	// fw4 stop flushes the separate AWG table. Use the existing inventory,
	// even with WAN down. Never delay the forwarding guard on a module job.
	// Recheck queues outside the forwarding loop even with an intact
	// nft table: IFB and tc state can disappear independently of fw4.
	if obs.Firewall && (!obs.QoSTable || !loop.checkedQoS || !now.Before(loop.nextQoS)) {
		select {
		case loop.repairAWG <- obs.QoSTable:
			loop.checkedQoS = obs.QoSTable
			loop.nextQoS = now.Add(5 * time.Second)
		default:
		}
	}
	if !obs.WAN || !obs.Firewall {
		if !obs.Guard || obs.Capture {
			loop.down = false
		}
		return p.networkDown(store, loop, now, obs.Firewall)
	}
	if obs.Guard && !obs.Capture && loop.initialized && !loop.down && loop.delay == 0 &&
		loop.generation == r.Active && loop.pid > 1 && r.Protection == "active" && r.Pending == nil {
		if repaired, ok := p.restoreCapture(store, boot, r, loop.pid); ok {
			return p.supervisePriority(store, loop, r, repaired, now)
		}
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
		if loop.generation != obs.Generation || pidChanged {
			loop.discardGrants("policy")
			loop.invalidatePriority()
		}
		loop.generation = obs.Generation
		loop.pid = obs.PID
		return p.supervisePriority(store, loop, r, obs, now)
	}
	loop.invalidatePriority()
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

// fw4 reload installs the boot guard in place of the active table. Reuse
// only the previously verified process, without touching the journal, its
// selectors or DNS sockets. Any failed check falls back to normal reconcile.
func (p *PersistentBackend) restoreCapture(store *state.Store, boot bootRecord, r state.Record, pid int) (observer, bool) {
	var after observer
	if boot.Phase != "armed" || store.Verify(r.Active) != nil {
		return after, false
	}
	err := store.WithRecord(func(fresh state.Record) error {
		if !fresh.Enabled || fresh.Sequence != r.Sequence || fresh.Installation != r.Installation ||
			fresh.Active != r.Active || fresh.Pending != nil || fresh.Protection != "active" {
			return failure(3, "состояние изменилось при восстановлении перехвата")
		}
		return p.firewallIntent(func(stopped bool) error {
			if stopped || p.networkCheck() != nil {
				return failure(3, "сеть не готова к восстановлению перехвата")
			}
			for _, key := range forwardingKeys {
				if v, err := p.readSys(key); err != nil || v != boot.Forwarding[key] {
					return failure(3, "режим пересылки изменился")
				}
			}
			before, err := p.observe(fresh)
			if err != nil || !before.WAN || !before.Firewall || !before.Guard || before.Capture || !p.c.bootGuardOnly() {
				return failure(3, "не подтверждена защита при перезагрузке firewall")
			}
			live, err := p.observeRuntime(fresh, before)
			if err != nil || !live.Healthy || live.PID != pid || live.Generation != fresh.Active {
				return failure(3, "работающий движок не подтверждён")
			}
			if err = p.setCapture(true, true); err != nil {
				return err
			}
			after, err = p.observe(fresh)
			if err != nil || !after.WAN || !after.Firewall || !after.Guard || !after.Capture ||
				!after.Healthy || after.PID != pid || after.Generation != fresh.Active {
				_ = p.Hold()
				return failure(5, "перехват после перезагрузки firewall не подтверждён")
			}
			return nil
		})
	})
	return after, err == nil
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
func (p *PersistentBackend) Supervise(ctx context.Context, store *state.Store, repairAWG func(bool) bool) error {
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
	defer p.releaseStandby(store)
	var loop supervisorState
	requests := make(chan bool)
	loop.repairAWG = requests
	workerCtx, stopWorker := context.WithCancel(ctx)
	stopped := make(chan struct{})
	// Wait for an in-flight repair before the old core hands QoS back
	// to nft, otherwise it can reinstall queues during a downgrade.
	defer func() { stopWorker(); close(requests); <-stopped }()
	go func() {
		defer close(stopped)
		for present := range requests {
			// Missing tables are retried by the normal poll. A hot update
			// may overlap an in-flight service job holding the AWG lock.
			for !repairAWG(present) && present {
				select {
				case <-workerCtx.Done():
					return
				case <-time.After(time.Second):
				}
			}
		}
	}()
	go p.watchFeeds(ctx, store)
	defer loop.invalidatePriority()
	defer loop.discardGrants("restart")
	commands := make(chan geoCommand)
	srv, err := p.geoServer(commands)
	if err != nil {
		return err
	}
	defer srv.Close()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	_ = p.superviseStep(store, &loop, time.Now())
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			_ = p.superviseStep(store, &loop, time.Now())
		case cmd := <-commands:
			cmd.reply <- p.handleGeo(store, &loop, cmd)
		}
	}
}
