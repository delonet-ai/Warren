package lab

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"warren/core/routing"
	"warren/core/state"
)

type traceTransport func(*http.Request) (*http.Response, error)

func (f traceTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTraceRetryOnlyBeforeHeaders(t *testing.T) {
	const ip = "192.0.2.8"
	p := PersistentBackend{binding: Binding{ExpectedIPv4s: []string{ip}}}
	for _, tc := range []struct {
		name     string
		retry    bool
		firstErr error
		body     string
		calls    int
		success  bool
	}{
		{"timeout", true, context.DeadlineExceeded, "", 2, true},
		{"general", false, context.DeadlineExceeded, "", 1, false},
		{"wrong exit", true, nil, "ip=192.0.2.9", 1, false},
		{"bad body", true, nil, "invalid", 1, false},
		{"cancelled", true, context.Canceled, "", 1, false},
		{"transport error", true, io.ErrUnexpectedEOF, "", 1, false},
		{"healthy", true, nil, "ip=" + ip, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			deadline, _ := ctx.Deadline()
			calls := 0
			client := &http.Client{Transport: traceTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				end, ok := req.Context().Deadline()
				if !ok || end.After(deadline) || (calls == 1 && tc.retry) != end.Before(deadline) {
					t.Fatal("unexpected deadline")
				}
				body := tc.body
				if calls == 1 && tc.firstErr != nil {
					return nil, tc.firstErr
				}
				if calls > 1 {
					body = "ip=" + ip
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			err := p.requestTrace(ctx, client, tc.retry)
			if calls != tc.calls || (err == nil) != tc.success {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
			if tc.name == "wrong exit" && !errors.Is(err, errUnexpectedExit) {
				t.Fatal("wrong exit lost")
			}
		})
	}
}

type persistentRunner struct {
	*fakeRunner
	backend               *PersistentBackend
	engine                *instance
	kernelOffload         bool
	offloadInventoryError bool
	badCache              bool
	drift                 string
	starts                int
	capture               bool
	wan                   bool
	firewallDown          bool
	qosTable              bool
	standby, alienStandby bool
	coreEnabled           bool
	failCoreDisable       bool
	wanUnavailable        bool
}

func (r *persistentRunner) Run(ctx context.Context, args []string, in []byte) ([]byte, error) {
	cmd := strings.Join(args, " ")
	if cmd == "nft -j list ruleset" {
		if r.offloadInventoryError {
			return nil, errors.New("inventory unavailable")
		}
		if r.kernelOffload {
			return []byte(`{"nftables":[{"flowtable":{"family":"inet","table":"fw4","name":"ft"}}]}`), nil
		}
		return []byte(`{"nftables":[]}`), nil
	}
	if cmd == "nft -j list tables" {
		tables := []any{}
		if r.standby {
			tables = append(tables, nftObject{"table": nftObject{"family": "inet", "name": standbyTable}})
		}
		if r.qosTable {
			tables = append(tables, map[string]any{"table": map[string]string{"family": "inet", "name": "warren_qos"}})
		}
		if !r.firewallDown {
			tables = append(tables, map[string]any{"table": map[string]string{"family": "inet", "name": "fw4"}})
		}
		if r.table {
			tables = append(tables, map[string]any{"table": map[string]string{"family": "inet", "name": Table}})
		}
		return pretty(map[string]any{"nftables": tables}), nil
	}
	if cmd == "fw4 check" {
		return nil, nil
	}
	if cmd == "fw4 restart" {
		r.firewallDown = false
		r.capture = false
		return nil, nil
	}
	if strings.HasSuffix(args[0], "/etc/init.d/firewall") && len(args) > 1 && args[1] == "enabled" {
		return nil, nil
	}
	if strings.HasSuffix(args[0], bootCoreInit) {
		if args[1] == "disable" && r.failCoreDisable {
			return nil, errors.New("core disable interrupted")
		}
		r.coreEnabled = args[1] == "enable"
		return nil, nil
	}
	if strings.HasSuffix(args[0], bootGuardInit) {
		return nil, nil
	}
	if cmd == "ubus call network.interface.wan status" {
		if r.wanUnavailable {
			return nil, errors.New("WAN inventory unavailable")
		}
		return pretty(map[string]bool{"up": r.wan}), nil
	}
	if cmd == "nft -j list table inet "+standbyTable {
		comment := tag(r.spec)
		if r.alienStandby {
			comment = "foreign"
		}
		return pretty(nftObject{"nftables": []any{nftObject{"table": nftObject{"family": "inet", "name": standbyTable, "comment": comment}}}}), nil
	}
	if cmd == "nft -f -" {
		if strings.Contains(string(in), dropStandby) {
			r.standby = false
		}
		if strings.Contains(string(in), "create table inet "+standbyTable) {
			if r.standby {
				return nil, errors.New("duplicate standby")
			}
			r.standby = true
		}
		if string(in) == dropStandby {
			return nil, nil
		}
		r.capture = strings.Contains(string(in), "chain capture")
	}
	if cmd == "nft -j list table inet "+Table {
		comment := tag(r.spec)
		if r.foreign {
			comment = "another-owner"
		}
		entries := []any{nftObject{"table": nftObject{"family": "inet", "name": Table, "comment": comment}}}
		add := func(k string, o nftObject) {
			o["table"] = Table
			o["family"] = "inet"
			entries = append(entries, nftObject{k: o})
		}
		add("set", nftObject{"name": "ingress", "type": "ifname", "elem": r.spec.Interfaces})
		add("set", nftObject{"name": "sources", "type": "ipv4_addr", "elem": r.spec.Sources})
		for name, ch := range wantedChains(r.spec) {
			if name != "guard" && !r.capture {
				continue
			}
			add("chain", nftObject{"name": name, "type": ch.Type, "hook": ch.Hook, "policy": ch.Policy, "prio": ch.Prio})
			for i, expr := range ch.Rules {
				if r.drift == "missing-"+name && i == len(ch.Rules)-1 {
					continue
				}
				add("rule", nftObject{"chain": name, "expr": expr})
			}
		}
		return pretty(map[string]any{"nftables": entries}), nil
	}
	if cmd == "ip -j -4 rule show" && r.rule {
		mark := "0x40000000"
		if r.drift == "mark" {
			mark = "0x1"
		}
		return []byte(`[{"priority":11000,"table":602,"src":"all","fwmark":"` + mark + `","fwmask":"0x40000000"}]`), nil
	}
	if cmd == "ip -N -j -4 route show table all" {
		if !r.route {
			return []byte(`[]`), nil
		}
		proto := 186
		if r.drift == "proto" {
			proto = 99
		}
		return pretty([]any{map[string]any{"table": 602, "type": 2, "dst": "default", "dev": "lo", "protocol": proto}}), nil
	}
	if strings.HasPrefix(cmd, "ubus call service list ") {
		if r.engine == nil {
			return []byte(`{}`), nil
		}
		return pretty(map[string]any{engineService: map[string]any{"instances": map[string]any{"engine": r.engine}}}), nil
	}
	if cmd == "/etc/init.d/"+engineService+" stop" {
		r.engine = nil
		return nil, nil
	}
	if cmd == "/etc/init.d/"+engineService+" start" {
		if !r.table {
			return nil, errors.New("engine start before guard")
		}
		data, e := os.ReadFile(filepath.Join(filepath.Dir(r.backend.work), "launch.json"))
		if e != nil {
			return nil, e
		}
		var launch map[string]string
		if e = json.Unmarshal(data, &launch); e != nil {
			return nil, e
		}
		home := filepath.Join(r.backend.work, launch["generation"])
		binary := filepath.Join(r.backend.root, "objects", launch["engine_sha256"], "mihomo")
		r.engine = &instance{Running: true, PID: 12345, Command: []string{binary, "-d", home, "-f", filepath.Join(home, "mihomo.yaml")}}
		r.starts++
		return nil, nil
	}
	if len(args) == 3 && args[1] == "-warren-cache-init" {
		return nil, os.WriteFile(args[2], []byte(strings.Repeat("test-cache", 1024)), 0600)
	}
	if len(args) == 3 && args[1] == "-warren-cache-check" {
		if r.badCache {
			return nil, errors.New("corrupt test database")
		}
		return nil, nil
	}
	if strings.HasSuffix(cmd, "/mihomo -v") {
		return []byte("Mihomo Meta " + PatchedEngineVersion + " linux arm64"), nil
	}
	if strings.Contains(cmd, "/mihomo -t ") {
		return nil, nil
	}
	return r.fakeRunner.Run(ctx, args, in)
}
func persistentFixture(t *testing.T) (*state.Store, state.Input, *PersistentBackend, *persistentRunner) {
	t.Helper()
	m, e := routing.ReadModel("../../docs/warren-next/examples/routing-policy.json")
	if e != nil {
		t.Fatal(e)
	}
	for i := range m.Endpoints {
		m.Endpoints[i].Server = "203.0.113.2"
	}
	prepared, e := routing.Load(m, "../../docs/warren-next/examples/lists")
	if e != nil {
		t.Fatal(e)
	}
	creds := map[string]routing.Credential{}
	short := "0123456789abcdef"
	for _, ep := range m.Endpoints {
		creds[ep.CredentialRef] = routing.Credential{SchemaVersion: 1, UUID: "deadc0de-1234-4234-8234-123456789abc", ServerName: "origin.example.test", PublicKey: strings.Repeat("A", 43), ShortID: &short, Fingerprint: "chrome", Flow: "xtls-rprx-vision", PacketEncoding: "xudp"}
	}
	_, files, e := routing.CompileLab(prepared, creds, "192.168.1.1")
	if e != nil {
		t.Fatal(e)
	}
	base := t.TempDir()
	bundle := filepath.Join(base, "bundle")
	if e = routing.WriteBundle(bundle, files); e != nil {
		t.Fatal(e)
	}
	s, e := state.Init(filepath.Join(base, "store"))
	if e != nil {
		t.Fatal(e)
	}
	ss, _ := s.Status()
	b := Binding{Version: 1, Installation: ss.Record.Installation, WANInterface: "eth0", WANMAC: "02:00:00:00:00:01", LANIP: "192.168.1.1", LANPrefix: "192.168.1.0/24", Interfaces: m.Settings.SourceInterfaces, Sources: m.Settings.ManagedSources, ProbeGroup: m.Groups[0].ID, ExpectedIPv4: "203.0.113.1"}
	spec := b.spec()
	spec.Mode = "isolated-w3-runtime"
	r := &persistentRunner{fakeRunner: &fakeRunner{spec: spec}, wan: true}
	p := &PersistentBackend{binding: b, root: filepath.Join(base, "store"), work: filepath.Join(base, "runtime", b.Installation)}
	p.c = &Controller{spec: spec, runner: r, inspect: func(Spec) error { return nil }, inspectRecovery: func(Spec) error { return nil }}
	p.probeHTTP = func() error { return nil }
	p.probeDNS = func(state.View, bool) error { return nil }
	p.waitGone = func(int) error { return nil }
	p.ready = func(v state.View) bool {
		return r.engine != nil && r.engine.Running && r.engine.Command[2] == filepath.Join(p.work, v.ID)
	}
	r.backend = p
	engine := filepath.Join(base, "fake-engine")
	if e = os.WriteFile(engine, []byte("engine"), 0700); e != nil {
		t.Fatal(e)
	}
	return s, state.Input{Bundle: bundle, Engine: engine, EngineSHA256: digest([]byte("engine")), EngineBuild: PatchedEngineVersion}, p, r
}

func TestPersistentNetworkRejectsDriftAndForeignServices(t *testing.T) {
	_, _, p, r := persistentFixture(t)
	r.rule = true
	r.route = true
	for _, drift := range []string{"mark", "proto"} {
		r.drift = drift
		if _, _, e := p.kernelInventory(); e == nil {
			t.Fatal("foreign kernel tuple accepted", drift)
		}
	}
	r.drift = ""
	if err := p.networkCheck(); err == nil || routing.ExitCode(err) != 3 {
		t.Fatal("claimed matching policy route without owning the guard")
	}
	r.foreign = true
	r.table = true
	if e := p.Hold(); e == nil {
		t.Fatal("foreign guard replaced")
	}
	r.foreign = false
	r.engine = &instance{Running: true, PID: 12345, Command: []string{"/foreign/engine", "-d", "/foreign/home", "-f", "/foreign/config"}}
	if e := p.stopEngine(); e == nil || r.engine == nil {
		t.Fatal("foreign service stopped")
	}
}

func TestPersistentWorkspaceAndRecoveryOwnOnlyTheirResources(t *testing.T) {
	s, in, p, r := persistentFixture(t)
	g, e := s.Stage(in)
	if e != nil {
		t.Fatal(e)
	}
	v := state.View{Generation: g, EngineHome: filepath.Join(p.root, "generations", g.ID, "engine"), EnginePath: filepath.Join(p.root, "objects", in.EngineSHA256, "mihomo"), CacheRoot: filepath.Join(p.root, "cache")}
	if e = p.Check(v); e == nil {
		t.Fatal("unpinned engine admitted")
	}
	v.EngineSHA256 = PatchedEngineSHA256
	originalScope := p.binding.Sources
	p.binding.Sources = []string{"198.51.100.0/24"}
	if _, e = p.config(v); e == nil {
		t.Fatal("generation scope drift admitted")
	}
	p.binding.Sources = originalScope
	if e = p.Check(v); e != nil {
		t.Fatal(e)
	}
	if r.table || r.starts != 0 {
		t.Fatal("candidate check changed live network/process")
	}
	if _, e = os.Stat(filepath.Join(v.CacheRoot, "cache.db")); !os.IsNotExist(e) {
		t.Fatal("syntax check wrote shared cache")
	}
	original, _ := os.ReadFile(filepath.Join(v.EngineHome, "mihomo.yaml"))
	if e = p.Activate(v); e != nil {
		t.Fatal(e)
	}
	checks := 0
	p.probeHTTP = func() error {
		checks++
		if checks < 3 {
			return errors.New("listener warming up")
		}
		return nil
	}
	if e = p.Probe(v); e != nil {
		t.Fatal(e)
	}
	if checks != 3 {
		t.Fatal("startup post-check did not retry")
	}
	cacheInfo, e := os.Stat(filepath.Join(v.CacheRoot, "cache.db"))
	if e != nil || cacheInfo.Mode().Perm() != 0600 {
		t.Fatal("runtime cache permissions")
	}
	if r.starts != 1 || !r.route || !r.rule || !r.table {
		t.Fatal("runtime not activated")
	}
	copy, _ := os.ReadFile(filepath.Join(p.work, v.ID, "mihomo.yaml"))
	if !strings.Contains(string(copy), `"name": "w3-check"`) {
		t.Fatal("private post-check listener absent")
	}
	untouched, _ := os.ReadFile(filepath.Join(v.EngineHome, "mihomo.yaml"))
	if string(original) != string(untouched) {
		t.Fatal("immutable bundle modified")
	}
	link, e := os.Readlink(filepath.Join(p.work, v.ID, "cache.db"))
	if e != nil || link != filepath.Join(v.CacheRoot, "cache.db") {
		t.Fatal("cache not shared safely")
	}
	if e = p.Disable(); e != nil {
		t.Fatal(e)
	}
	if r.table || r.rule || r.route || r.engine != nil {
		t.Fatal("explicit recover left own resources")
	}
	if _, e = os.Stat(filepath.Join(filepath.Dir(p.work), "launch.json")); !os.IsNotExist(e) {
		t.Fatal("stale launch marker survived recovery")
	}
}

func TestRuntimeBindingValidationAndScope(t *testing.T) {
	if len(filepath.Join(runtimeHome, strings.Repeat("a", 32), strings.Repeat("b", 32), "run/controller.sock")) > 107 {
		t.Fatal("native socket exceeds Linux sockaddr_un budget")
	}
	_, _, p, _ := persistentFixture(t)
	if e := p.binding.validate(); e != nil {
		t.Fatal(e)
	}
	b := p.binding
	b.Interfaces = []string{b.WANInterface}
	if e := b.validate(); e == nil {
		t.Fatal("WAN accepted as ingress")
	}
	b = p.binding
	b.ProbeGroup = "general\nproxy: DIRECT"
	if e := b.validate(); e == nil {
		t.Fatal("probe injection accepted")
	}
}

// Only these tests substitute an artificial executable for engine admission.
// The native constructor exposes no such override.
type admittedFake struct{ *PersistentBackend }

func (b admittedFake) Check(v state.View) error {
	v.EngineSHA256 = PatchedEngineSHA256
	return b.PersistentBackend.Check(v)
}
func (b admittedFake) Activate(v state.View) error {
	v.EngineSHA256 = PatchedEngineSHA256
	return b.PersistentBackend.Activate(v)
}

func TestJournalWithPlatformAdapterRollbackAndDoubleFailure(t *testing.T) {
	s, in, p, r := persistentFixture(t)
	a, e := s.Stage(in)
	if e != nil {
		t.Fatal(e)
	}
	c := state.NewCoordinator(s, admittedFake{p})
	if e = c.Apply(1); e != nil {
		t.Fatal(e)
	}
	in.ExpectedRevision = 1
	next, e := s.Stage(in)
	if e != nil {
		t.Fatal(e)
	}
	p.probeHTTP = func() error {
		if r.engine != nil && filepath.Base(r.engine.Command[2]) == next.ID {
			return errors.New("candidate exit unavailable")
		}
		return nil
	}
	if e = c.Apply(2); e == nil || routing.ExitCode(e) != 4 {
		t.Fatal("failed candidate became a success", e)
	}
	ss, _ := s.Status()
	if ss.Record.Active != a.ID || ss.Record.Last.Result != "rolled_back" || filepath.Base(r.engine.Command[2]) != a.ID {
		t.Fatal("previous route not restored")
	}
	p.probeHTTP = func() error { return errors.New("both exits unavailable") }
	if e = c.Apply(2); routing.ExitCode(e) != 5 {
		t.Fatal("double failure not degraded", e)
	}
	ss, _ = s.Status()
	if ss.Record.Last.Result != "degraded" || ss.Record.Protection != "hold" || !r.table {
		t.Fatal("double failure released guard")
	}
	if e = c.Recover(2); e != nil {
		t.Fatal(e)
	}
	if r.engine != nil || r.table || r.rule || r.route {
		t.Fatal("explicit recover did not restore stock state")
	}
}

func TestUnexpectedExitCannotBeErasedByRetry(t *testing.T) {
	for _, tc := range []struct {
		name    string
		badBase bool
		want    string
		code    int
	}{
		{"rollback", false, "rolled_back", 4},
		{"double_failure", true, "degraded", 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, in, p, r := persistentFixture(t)
			base, e := s.Stage(in)
			if e != nil {
				t.Fatal(e)
			}
			c := state.NewCoordinator(s, admittedFake{p})
			if e = c.Apply(1); e != nil {
				t.Fatal(e)
			}
			in.ExpectedRevision = 1
			target, e := s.Stage(in)
			if e != nil {
				t.Fatal(e)
			}
			calls := map[string]int{}
			p.probeHTTP = func() error {
				id := filepath.Base(r.engine.Command[2])
				calls[id]++
				if calls[id] == 1 && (id == target.ID || tc.badBase) {
					return p.checkTrace("ip=198.51.100.9\n")
				}
				return p.checkTrace("ip=" + p.binding.ExpectedIPv4 + "\r\n")
			}
			e = c.Apply(2)
			if e == nil || routing.ExitCode(e) != tc.code {
				t.Fatalf("wrong exit accepted or wrong result: %v, probes %v", e, calls)
			}
			snap, e := s.Status()
			if e != nil {
				t.Fatal(e)
			}
			rec := snap.Record
			if calls[target.ID] != 1 || calls[base.ID] != 1 || rec.Active != base.ID || rec.Pending != nil || rec.Last.Result != tc.want || !r.table || r.capture == tc.badBase {
				t.Fatalf("wrong recovery result: %+v, probes %v, capture %t", rec, calls, r.capture)
			}
			if tc.badBase && rec.Protection != "hold" {
				t.Fatal("double failure released protection")
			}
		})
	}
}

func TestFirstApplyRejectsAmbiguousExitWithoutRetry(t *testing.T) {
	s, in, p, r := persistentFixture(t)
	if _, e := s.Stage(in); e != nil {
		t.Fatal(e)
	}
	checks := 0
	p.probeHTTP = func() error {
		checks++
		if checks == 1 {
			return p.checkTrace("ip=" + p.binding.ExpectedIPv4 + "\nip=198.51.100.9\n")
		}
		return nil
	}
	if e := state.NewCoordinator(s, admittedFake{p}).Apply(1); routing.ExitCode(e) != 5 {
		t.Fatal("ambiguous trace accepted", e)
	}
	snap, e := s.Status()
	if e != nil || checks != 1 || snap.Record.Active != "" || snap.Record.Protection != "hold" || !r.table || r.capture {
		t.Fatalf("unsafe first apply incorrectly released: checks=%d, %v", checks, e)
	}
}

func TestStandbyDNSLifecycle(t *testing.T) {
	s, p, r, _ := bootFixture(t)
	if !r.standby || !r.capture {
		t.Fatal("DNS not armed with capture")
	}
	b := standbyRules(r.spec)
	for _, part := range []string{"priority -99;", "iifname @ingress ip saddr @sources meta l4proto { tcp, udp } th dport 53", r.spec.LANIP + ":1053", tag(r.spec), nftSet(r.spec.Sources, false), nftSet(r.spec.Interfaces, true)} {
		if !strings.Contains(b, part) {
			t.Fatal("missing DNS constraint", part)
		}
	}
	if strings.Contains(b, "forward") || strings.Contains(b, "tproxy") {
		t.Fatal("standby must be DNS only")
	}
	if err := p.setCapture(true, true); err != nil || !r.standby {
		t.Fatal("repeat", err)
	}
	if err := p.releaseStandby(s); err != nil || r.standby || !r.capture {
		t.Fatal("downgrade", err)
	}
	if err := p.setCapture(true, true); err != nil {
		t.Fatal(err)
	}
	if err := p.Hold(); err != nil || r.standby || r.capture || !r.table {
		t.Fatal("hold", err)
	}
	r.alienStandby = true
	r.standby = true
	if p.setCapture(true, true) == nil || r.capture || !r.standby {
		t.Fatal("foreign table claimed")
	}
	if p.releaseStandby(s) == nil || !r.standby {
		t.Fatal("foreign table removed")
	}
}
