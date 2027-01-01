package lab

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"warren/core/routing"
	"warren/core/state"
)

func makeCheckDir(parent string) (string, error) { return os.MkdirTemp(parent, "check-") }
func removeCheckDir(dir string)                  { _ = os.RemoveAll(dir) }

type instance struct {
	Running bool     `json:"running"`
	PID     int      `json:"pid"`
	Command []string `json:"command"`
}

func (p *PersistentBackend) engineInstance() (*instance, error) {
	b, e := p.c.run([]string{"ubus", "call", "service", "list", string(pretty(map[string]string{"name": engineService}))}, nil)
	if e != nil {
		return nil, failure(4, "procd inventory недоступен")
	}
	var doc map[string]struct {
		Instances map[string]instance `json:"instances"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return nil, failure(4, "неверный procd inventory")
	}
	service, found := doc[engineService]
	if !found || len(service.Instances) == 0 {
		return nil, nil
	}
	x, ok := service.Instances["engine"]
	if !ok || len(service.Instances) != 1 || len(x.Command) != 5 {
		return nil, failure(3, "procd service принадлежит другому владельцу")
	}
	cmd := x.Command
	home, binary := cmd[2], cmd[0]
	id, sha := filepath.Base(home), filepath.Base(filepath.Dir(binary))
	if !tokenPattern.MatchString(id) || !hex256.MatchString(sha) || home != filepath.Join(p.work, id) ||
		binary != filepath.Join(p.root, "objects", sha, "mihomo") || cmd[1] != "-d" || cmd[3] != "-f" || cmd[4] != filepath.Join(home, "mihomo.yaml") || (x.Running && x.PID <= 1) {
		return nil, failure(3, "procd command не соответствует владельцу runtime")
	}
	return &x, nil
}
func (p *PersistentBackend) stopEngine() error {
	x, e := p.engineInstance()
	if e != nil {
		return e
	}
	if x == nil {
		return nil
	}
	if e = p.c.command("/etc/init.d/"+engineService, "stop"); e != nil {
		return e
	}
	if !x.Running {
		return nil
	}
	if p.waitGone != nil {
		return p.waitGone(x.PID)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if e = syscall.Kill(x.PID, 0); errors.Is(e, syscall.ESRCH) {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return failure(5, "предыдущий движок не остановился; guard сохранён")
}
func (p *PersistentBackend) Activate(v state.View) (result error) {
	defer func() { p.noteFailure("activate", v.ID, result) }()
	if _, e := p.config(v); e != nil {
		return e
	}
	if e := p.Hold(); e != nil {
		return e
	}
	if e := p.stopEngine(); e != nil {
		return e
	}
	if e := p.ensureWork(); e != nil {
		return e
	}
	if !tokenPattern.MatchString(v.ID) {
		return failure(2, "неверный generation ID")
	}
	dir := filepath.Join(p.work, v.ID)
	if e := os.RemoveAll(dir); e != nil {
		return e
	}
	if e := p.workspace(v, dir); e != nil {
		return e
	}
	if e := p.prepareCache(v); e != nil {
		return e
	}
	cache := filepath.Join(v.CacheRoot, "cache.db")
	if e := os.Symlink(cache, filepath.Join(dir, "cache.db")); e != nil {
		return e
	}
	launch := map[string]string{"installation": p.binding.Installation, "generation": v.ID, "engine_sha256": v.EngineSHA256}
	if e := atomicPrivate(filepath.Join(filepath.Dir(p.work), "launch.json"), pretty(launch)); e != nil {
		return e
	}
	if e := p.c.command("/etc/init.d/"+engineService, "start"); e != nil {
		return e
	}
	return p.installRouting()
}
func (p *PersistentBackend) versionReady(v state.View) bool {
	if p.ready != nil {
		return p.ready(v)
	}
	x, e := p.engineInstance()
	if e != nil || x == nil || !x.Running || x.Command[0] != v.EnginePath || x.Command[2] != filepath.Join(p.work, v.ID) {
		return false
	}
	return controllerReady(x.Command[2], PatchedEngineVersion)
}
func (p *PersistentBackend) httpProbe() error {
	if p.probeHTTP != nil {
		return p.probeHTTP()
	}
	return p.traceVia("1537")
}

// Never defer a candidate or rollback check. During a restart the supervisor
// can verify a previously committed pool asynchronously if every route to
// that pool goes through a managed selector, initially pinned to REJECT.
func (p *PersistentBackend) deferMainProbe(v state.View) bool {
	if !v.Rejoining || v.RollbackID != "" {
		return false
	}
	for _, g := range p.gates() {
		if g.id == p.binding.ProbeGroup && g.geo != nil && g.geo.Main && g.geo.Strategy != "" && len(g.geo.Candidates) > 0 {
			return true
		}
	}
	return false
}
func (p *PersistentBackend) startupProbe() error {
	// A dead first member must not prevent startup on a verified backup.
	for _, g := range p.gates() {
		if g.id == p.binding.ProbeGroup && g.geo != nil {
			return g.probe()
		}
	}
	return p.httpProbe()
}
func (p *PersistentBackend) traceVia(port string) error {
	proxy, _ := url.Parse("http://127.0.0.1:" + port)
	tr := &http.Transport{Proxy: http.ProxyURL(proxy)}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return p.requestTrace(ctx, client, port != "1537")
}

func (p *PersistentBackend) requestTrace(ctx context.Context, client *http.Client, retryTimeout bool) error {
	// Share a single deadline. Never retry a response, including a wrong IP,
	// an HTTP error, or a partial trace, via a different connection.
	first := ctx
	if retryTimeout {
		var cancel context.CancelFunc
		first, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}
	req, _ := http.NewRequestWithContext(first, "GET", "https://1.1.1.1/cdn-cgi/trace", nil)
	r, e := client.Do(req)
	if retryTimeout && r == nil && errors.Is(e, context.DeadlineExceeded) && ctx.Err() == nil {
		r, e = client.Do(req.Clone(ctx))
	}
	if e != nil {
		return failure(4, "proxy post-check недоступен: "+e.Error())
	}
	defer r.Body.Close()
	b, e := io.ReadAll(io.LimitReader(r.Body, 8193))
	if e != nil || r.StatusCode != 200 || len(b) > 8192 {
		return failure(4, "неверный ответ proxy post-check")
	}
	return p.checkTrace(string(b))
}

func (p *PersistentBackend) checkTrace(trace string) error {
	found := false
	for _, line := range strings.Split(trace, "\n") {
		if ip, ok := strings.CutPrefix(strings.TrimSuffix(line, "\r"), "ip="); ok {
			if found {
				return errUnexpectedExit
			}
			if e := p.acceptExit(ip); e != nil {
				return e
			}
			found = true
		}
	}
	if !found {
		return failure(4, "в ответе proxy post-check отсутствует IP выхода")
	}
	return nil
}

// A positive observation of the wrong exit must survive listener warm-up
// retries. Keep the routing error code and never include the observed address.
var errUnexpectedExit = failure(4, "выход proxy post-check не совпал с ожидаемым")

func (p *PersistentBackend) acceptExit(ip string) error {
	values, e := p.binding.expectedExits()
	if e != nil {
		return e
	}
	for _, value := range values {
		if ip == value {
			return nil
		}
	}
	return errUnexpectedExit
}

// CheckExit only tests the explicitly selected proxy exit; it never installs
// capture or claims that a LAN client's route has been verified.
func (p *PersistentBackend) CheckExit() error {
	b, e := p.runningPolicy()
	if e != nil {
		return e
	}
	return b.httpProbe()
}
func (p *PersistentBackend) Probe(v state.View) (result error) {
	defer func() { p.noteFailure("probe", v.ID, result) }()
	scoped, err := p.forGeneration(v.ID)
	if err != nil {
		return err
	}
	p = scoped
	deadline := time.Now().Add(15 * time.Second)
	for !p.versionReady(v) {
		if time.Now().After(deadline) {
			return failure(4, "движок не подтвердил готовность")
		}
		time.Sleep(100 * time.Millisecond)
	}
	var checkedPID int
	if v.RollbackID != "" {
		checkedPID = p.generationPID(v.ID)
	}
	deferred := p.deferMainProbe(v)
	var probeErr error
	for attempt := 0; attempt < 5; attempt++ {
		probeErr = p.cacheLinked(v.ID)
		if probeErr == nil {
			probeErr = p.dnsProbe(v, true)
		}
		if probeErr == nil {
			probeErr = p.dnsProbe(v, false)
		}
		if probeErr == nil && !deferred {
			probeErr = p.startupProbe()
		}
		if probeErr == nil || errors.Is(probeErr, errUnexpectedExit) {
			break
		}
		if attempt < 4 {
			time.Sleep(500 * time.Millisecond)
		}
	}
	if probeErr != nil {
		return probeErr
	}
	if len(p.gates()) != 0 {
		if e := p.refreshPriority(v.ID, deferred); e != nil {
			_ = p.Hold()
			return e
		}
	}
	if e := p.cacheLinked(v.ID); e != nil {
		return e
	}
	owned, e := p.c.owned()
	if e != nil {
		return e
	}
	if !owned {
		return failure(5, "guard исчез во время post-check")
	}
	rule, route, e := p.kernelInventory()
	if e != nil {
		return e
	}
	if !rule || !route {
		return failure(5, "policy routing не подтверждён")
	}
	if e = p.setCapture(true, true); e != nil {
		return e
	}
	if _, capture, err := p.c.inspectRules(); err != nil || !capture || !p.versionReady(v) || p.cacheLinked(v.ID) != nil {
		_ = p.Hold()
		return failure(5, "движок или перехват потерял готовность; запрошена защита")
	}
	if checkedPID > 1 && checkedPID == p.generationPID(v.ID) {
		// Best effort tmpfs hint only. Without it the supervisor rechecks a PID
		// change by the conservative path, even if rollback itself succeeded.
		_ = atomicPrivate(filepath.Join(p.work, v.ID, "rollback-probe.json"), pretty(rollbackProbe{v.RollbackID, checkedPID}))
	}
	return nil
}

// Failed native operations leave a bounded diagnostic in private tmpfs only.
// Raw engine output/configs are never included, and healthy probes write nothing.
func (p *PersistentBackend) noteFailure(stage, generation string, err error) {
	if err == nil || privateDir(p.work) != nil {
		return
	}
	reason := "платформенная операция завершилась ошибкой"
	if e, ok := err.(*routing.Error); ok {
		reason = e.Message
	}
	_ = atomicPrivate(filepath.Join(p.work, "last-failure.json"), pretty(map[string]any{"stage": stage, "generation": generation, "code": routing.ExitCode(err), "reason": reason, "at": time.Now().UTC().Format(time.RFC3339Nano)}))
}

func (p *PersistentBackend) RuntimeStatus(s *state.Store) (any, error) {
	snap, e := s.Status()
	if e != nil {
		return nil, e
	}
	p, e = p.forGeneration(snap.Record.Active)
	if e != nil {
		return nil, e
	}
	owned, e := p.c.owned()
	if e != nil {
		return nil, e
	}
	x, e := p.engineInstance()
	if e != nil {
		return nil, e
	}
	ready := false
	if x != nil && x.Running {
		ready = controllerReady(x.Command[2], PatchedEngineVersion)
	}
	boot, be := p.readBoot()
	armed := be == nil && boot.Phase == "armed"
	conflicts := make([]bootConflict, 0)
	if be != nil {
		conflicts = append(conflicts, bootConflict{"boot-manifest", "invalid", "Не удалось проверить журнал boot-защиты"})
	} else if armed {
		conflicts = p.bootConflicts(boot, false)
	}
	valid := armed && len(conflicts) == 0
	obs, observeError := p.observe(snap.Record)
	forwarding, _ := p.readSys("net/ipv4/ip_forward")
	offload := "unknown"
	if present, e := p.c.kernelFlowOffload(); e == nil {
		if present {
			offload = "present"
		} else {
			offload = "absent"
		}
	}
	identityMode := "wan-mac-legacy"
	if p.binding.DeviceIdentity != "" {
		identityMode = "hardware-pinned"
	}
	priority := "unused"
	gates := map[string]string{}
	var choices map[string]proxyChoice
	if ready && filepath.Base(x.Command[2]) == snap.Record.Active {
		choices = proxySnapshot(filepath.Join(x.Command[2], "run/controller.sock"))
	}
	for _, g := range p.gates() {
		status := "unknown"
		if choice := choices[g.name]; g.validChoice(choice) {
			status = "blocked"
			if choice.Now != "REJECT" {
				status = "enabled"
			}
		}
		gates[g.id] = status
		if g.id == p.binding.PriorityGroup {
			priority = status
		}
	}
	return map[string]any{"mode": "isolated-w3-runtime", "group_gates": gates, "priority_gate": priority, "priority_group": p.binding.PriorityGroup, "device_identity_mode": identityMode, "recorded_state": snap.Record, "guard_present": owned && obs.Guard, "guard_owned": owned, "dns_ready": obs.DNS, "runtime_healthy": observeError == nil && obs.Healthy, "observation_valid": observeError == nil, "wan_up": obs.WAN, "fw4_present": obs.Firewall, "engine_ready": ready, "kernel_flow_offload": offload, "cache_identity_valid": x != nil && p.cacheLinked(filepath.Base(x.Command[2])) == nil, "boot_protection_armed": armed, "boot_protection_valid": valid, "boot_conflicts": conflicts, "core_disable_pending": be == nil && boot.CoreDisablePending,
		"dns_scope": map[string]any{"mode": "managed-ingress-dnat", "system_dnsmasq_owned": false, "listener": p.binding.LANIP + ":1053", "interfaces": p.binding.Interfaces, "sources": p.binding.Sources, "capture_active": observeError == nil && obs.Capture}, "capture_present": observeError == nil && obs.Capture, "forwarding_fallback_closed": armed && forwarding == "0", "cold_boot_guarantee": false, "production_apply": false}, nil
}

type rollbackProbe struct {
	Operation string `json:"operation"`
	PID       int    `json:"pid"`
}

func (p *PersistentBackend) generationPID(id string) int {
	x, err := p.engineInstance()
	if err != nil || x == nil || !x.Running || x.Command[2] != filepath.Join(p.work, id) {
		return 0
	}
	return x.PID
}

func (p *PersistentBackend) verifiedRollback(r state.Record, obs observer) bool {
	if r.Last == nil || r.Last.Result != "rolled_back" || r.Pending != nil || obs.Generation != r.Active || !tokenPattern.MatchString(r.Active) || !tokenPattern.MatchString(r.Last.ID) || obs.PID <= 1 {
		return false
	}
	b, err := privateFile(filepath.Join(p.work, r.Active, "rollback-probe.json"), 512)
	var proof rollbackProbe
	return err == nil && routing.DecodeObject(b, &proof) == nil && proof.Operation == r.Last.ID && proof.PID == obs.PID
}
