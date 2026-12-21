package lab

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"warren/core/routing"
)

type fakeRunner struct {
	spec               Spec
	table, route, rule bool
	calls              []string
	failRule           bool
	offload            bool
	foreign            bool
}

func (f *fakeRunner) Run(_ context.Context, args []string, input []byte) ([]byte, error) {
	command := strings.Join(args, " ")
	f.calls = append(f.calls, command+" "+string(input))
	switch command {
	case "nft -j list tables":
		if f.table {
			return []byte(`{"nftables":[{"table":{"family":"inet","name":"warren_w2"}}]}`), nil
		}
		return []byte(`{"nftables":[]}`), nil
	case "nft -j list table inet warren_w2":
		comment := tag(f.spec)
		if f.foreign {
			comment = "another-owner"
		}
		return pretty(map[string]any{"nftables": []any{map[string]any{"table": map[string]any{"name": Table, "comment": comment}}}}), nil
	case "nft -c -f -":
		return nil, nil
	case "nft -f -":
		b := string(input)
		if strings.Contains(b, "table inet "+Table+" {") {
			f.table = true
		} else if strings.Contains(b, "delete table inet "+Table) {
			f.table = false
		}
		return nil, nil
	case "ip -j -4 rule show":
		if f.rule {
			return []byte(`[{"priority":11000,"table":602}]`), nil
		}
		return []byte(`[]`), nil
	case "ip -j -4 route show table all":
		if f.route {
			return []byte(`[{"table":602,"type":"local","dev":"lo","protocol":186}]`), nil
		}
		return []byte(`[]`), nil
	}
	if strings.HasPrefix(command, "uci ") {
		if f.offload {
			return []byte("1\n"), nil
		}
		return nil, nil
	}
	if strings.Contains(command, "/bin/mihomo -v") {
		return []byte("Mihomo Meta v1.19.34 linux arm64"), nil
	}
	if strings.Contains(command, "/bin/mihomo -t") {
		return nil, nil
	}
	if strings.HasPrefix(command, "ip -4 route add") {
		f.route = true
		return nil, nil
	}
	if strings.HasPrefix(command, "ip -4 rule add") {
		if f.failRule {
			return nil, errors.New("failure")
		}
		f.rule = true
		return nil, nil
	}
	if strings.HasPrefix(command, "ip -4 rule del") {
		f.rule = false
		return nil, nil
	}
	if strings.HasPrefix(command, "ip -4 route del") {
		f.route = false
		return nil, nil
	}
	return nil, errors.New("unexpected command: " + command)
}
func fixture(t *testing.T) (*Controller, *fakeRunner) {
	t.Helper()
	home := t.TempDir()
	if e := os.Chmod(home, 0700); e != nil {
		t.Fatal(e)
	}
	s := Spec{Version: 1, Mode: "isolated-w2-lab", Token: strings.Repeat("a", 32), WANInterface: "eth0", ExpectedWANMAC: "02:11:22:33:44:55", LANIP: "192.0.2.1", LANPrefix: "192.0.2.0/24", Interfaces: []string{"br-lan"}, Sources: []string{"192.0.2.0/24"}, EngineSHA256: digest([]byte("binary")), Artifacts: map[string]string{"bin/mihomo": digest([]byte("binary")), "engine/mihomo.yaml": digest([]byte("config"))}, Targets: []Target{{IP: "203.0.113.1", Port: 443}}}
	if e := s.Validate(); e != nil {
		t.Fatal(e)
	}
	for name, data := range map[string][]byte{"lab-spec.json": pretty(s), "bin/mihomo": []byte("binary"), "engine/mihomo.yaml": []byte("config")} {
		p := filepath.Join(home, name)
		_ = os.MkdirAll(filepath.Dir(p), 0700)
		if e := os.WriteFile(p, data, 0600); e != nil {
			t.Fatal(e)
		}
	}
	r := &fakeRunner{spec: s}
	c, e := newController(home, r, func(Spec) error { return nil })
	if e != nil {
		t.Fatal(e)
	}
	c.ready = func() bool { return true }
	return c, r
}
func TestApplyRecoveryOrderingAndIdempotency(t *testing.T) {
	c, r := fixture(t)
	if e := c.Recover(); e != nil {
		t.Fatal(e)
	}
	if r.table || r.route || r.rule {
		t.Fatal("empty recovery created network resources")
	}
	if e := c.Apply(); e != nil {
		t.Fatal(e)
	}
	if !r.table || !r.route || !r.rule {
		t.Fatal("missing active resource")
	}
	state, e := c.readState()
	if e != nil || state.Phase != "active" {
		t.Fatal("false activation state")
	}
	guard, route := -1, -1
	for i, v := range r.calls {
		if strings.HasPrefix(v, "nft -f -") && strings.Contains(v, "managed-forward-block") && guard < 0 {
			guard = i
		}
		if strings.HasPrefix(v, "ip -4 route add") {
			route = i
		}
	}
	if guard < 0 || route < guard {
		t.Fatal("routing installed before guard")
	}
	before := len(r.calls)
	if e = c.Apply(); e != nil {
		t.Fatal(e)
	}
	for _, v := range r.calls[before:] {
		if strings.Contains(v, "nft -f -") || strings.HasPrefix(v, "ip -4") {
			t.Fatal("idempotent apply mutated network")
		}
	}
	if e = c.Recover(); e != nil {
		t.Fatal(e)
	}
	if r.table || r.route || r.rule {
		t.Fatal("recovery left active resources")
	}
	state, _ = c.readState()
	if state.Phase != "recovered" {
		t.Fatal("recovery state")
	}
}
func TestPartialFailureRetainsGuardUntilExplicitRecovery(t *testing.T) {
	c, r := fixture(t)
	r.failRule = true
	if e := c.Apply(); e == nil {
		t.Fatal("fault not propagated")
	}
	if !r.table || !r.route {
		t.Fatal("failed apply released guard")
	}
	state, _ := c.readState()
	if state.Phase != "guarded" {
		t.Fatal("failed apply falsely committed")
	}
	r.failRule = false
	if e := c.Recover(); e != nil {
		t.Fatal(e)
	}
	if r.table || r.route || r.rule {
		t.Fatal("partial recovery left resources")
	}
}
func TestWrongDeviceForeignTableAndOffloadAreRejected(t *testing.T) {
	for _, kind := range []string{"device", "foreign", "offload", "artifact"} {
		t.Run(kind, func(t *testing.T) {
			c, r := fixture(t)
			switch kind {
			case "device":
				c.inspect = func(Spec) error { return failure(3, "wrong device") }
			case "foreign":
				r.table = true
				r.foreign = true
			case "offload":
				r.offload = true
			case "artifact":
				_ = os.WriteFile(filepath.Join(c.home, "engine/mihomo.yaml"), []byte("changed"), 0600)
			}
			if e := c.Apply(); e == nil {
				t.Fatal("unsafe apply allowed")
			}
			for _, v := range r.calls {
				if strings.HasPrefix(v, "nft -f -") || strings.HasPrefix(v, "ip -4") {
					t.Fatal("rejected preflight mutated state")
				}
			}
		})
	}
}
func TestRulesAreScopedAndKeepManagementBootstrap(t *testing.T) {
	c, _ := fixture(t)
	b := rules(c.spec, true, false)
	for _, want := range []string{"iifname @ingress ip saddr @sources", "fib daddr type local return", "ip daddr 192.0.2.0/24 return", "dnat ip to 192.0.2.1:1053", "meta mark set meta mark | 0x40000000", "managed-forward-block", "managed-ipv6-block"} {
		if !strings.Contains(b, want) {
			t.Fatalf("missing policy: %s", want)
		}
	}
	if strings.Contains(b, "hook output") {
		t.Fatal("router bootstrap intercepted")
	}
	c.spec.Interfaces = []string{"br-lan\"; flush ruleset"}
	if e := c.spec.Validate(); e == nil {
		t.Fatal("nft injection accepted")
	}
}
func TestSpecHashAndPrivateDescriptor(t *testing.T) {
	c, _ := fixture(t)
	if e := verify(c.home, c.spec); e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(describe(c.spec))
	if strings.Contains(string(b), "artifacts") || strings.Contains(string(b), c.spec.Artifacts["engine/mihomo.yaml"]) {
		t.Fatal("private artifact hash exposed")
	}
	c.spec.Targets[0].IP = "server.example.test"
	if e := c.spec.Validate(); e == nil {
		t.Fatal("unsupported fault target accepted")
	}
}

func TestActiveApplyRejectsChangedArtifact(t *testing.T) {
	c, _ := fixture(t)
	if e := c.Apply(); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(c.home, "engine/mihomo.yaml"), []byte("drift"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := c.Apply(); e == nil {
		t.Fatal("active manifest drift accepted")
	}
	if e := c.Recover(); e != nil {
		t.Fatal("drift prevented recovery", e)
	}
}

func TestHTTPConflictCodeAndMethods(t *testing.T) {
	c, r := fixture(t)
	r.table = true
	r.foreign = true
	w := httptest.NewRecorder()
	c.handler().ServeHTTP(w, httptest.NewRequest("POST", "/apply", nil))
	_, e := decodeResponse(w.Body.Bytes(), w.Code)
	if w.Code != 409 || routing.ExitCode(e) != 3 {
		t.Fatal("conflict code lost", w.Code, e)
	}
	w = httptest.NewRecorder()
	c.handler().ServeHTTP(w, httptest.NewRequest("GET", "/recover", nil))
	if w.Code != 405 {
		t.Fatal("mutation accepted by GET")
	}
}
func TestTwoControllersCannotMutateConcurrently(t *testing.T) {
	c, _ := fixture(t)
	other, e := newController(c.home, c.runner, c.inspect)
	if e != nil {
		t.Fatal(e)
	}
	if e = c.locked(func() error {
		if e := other.locked(func() error { t.Fatal("concurrent mutation entered"); return nil }); routing.ExitCode(e) != 3 {
			t.Fatal("missing operation conflict", e)
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	if e = other.locked(func() error { return nil }); e != nil {
		t.Fatal("lock not released", e)
	}
}

func TestEngineBuildPinIsExact(t *testing.T) {
	c, _ := fixture(t)
	if c.spec.engineVersion() != routing.EngineVersion {
		t.Fatal("legacy spec lost baseline engine pin")
	}
	c.spec.EngineVersion = PatchedEngineVersion
	if e := c.spec.Validate(); e != nil {
		t.Fatal(e)
	}
	if !engineVersionMatches([]byte(`{"meta":true,"version":"v1.19.34-warren.2"}`), PatchedEngineVersion) {
		t.Fatal("selected build rejected")
	}
	for _, payload := range []string{`{"version":"v1.19.34"}`, `{"version":"v1.19.34-warren.20"}`, `{"error":"v1.19.34-warren.2"}`, `invalid`} {
		if engineVersionMatches([]byte(payload), PatchedEngineVersion) {
			t.Fatal("wrong engine accepted", payload)
		}
	}
	c.spec.EngineVersion = "alpha-unpinned"
	if e := c.spec.Validate(); e == nil {
		t.Fatal("arbitrary engine build accepted")
	}
}

func TestBootstrapSnapshotBeforeMutation(t *testing.T) {
	for _, kind := range []string{"match", "drift", "multiple", "unavailable", "wrong-device"} {
		t.Run(kind, func(t *testing.T) {
			c, r := fixture(t)
			c.spec.Targets[0].Host = "endpoint.example.test"
			c.spec.BootstrapDNS = []string{"192.0.2.53"}
			if e := c.spec.Validate(); e != nil {
				t.Fatal(e)
			}
			c.lookup = func(_ context.Context, host, server string) ([]netip.Addr, error) {
				if kind == "wrong-device" {
					t.Fatal("DNS before identity check")
				}
				if host != "endpoint.example.test" || server != "192.0.2.53" {
					t.Fatal("inherited DNS")
				}
				switch kind {
				case "drift":
					return []netip.Addr{netip.MustParseAddr("203.0.113.2")}, nil
				case "multiple":
					return []netip.Addr{netip.MustParseAddr("203.0.113.1"), netip.MustParseAddr("203.0.113.2")}, nil
				case "unavailable":
					return nil, errors.New("DNS unavailable")
				}
				return []netip.Addr{netip.MustParseAddr("203.0.113.1")}, nil
			}
			if kind == "wrong-device" {
				c.inspect = func(Spec) error { return failure(3, "wrong device") }
			}
			e := c.Apply()
			if kind == "match" {
				if e != nil {
					t.Fatal(e)
				}
				return
			}
			if e == nil {
				t.Fatal("unsafe bootstrap accepted")
			}
			if r.table || r.route || r.rule {
				t.Fatal("failed DNS gate mutated network")
			}
		})
	}
	for _, host := range []string{"bad;flush-ruleset", "UPPER.example", "a..test", "203.0.113.1", "-a.test"} {
		if canonicalHost(host) {
			t.Fatal("bad host accepted", host)
		}
	}
}

func TestRecoverDoesNotRequireLiveIngress(t *testing.T) {
	c, r := fixture(t)
	if e := c.Apply(); e != nil {
		t.Fatal(e)
	}
	c.inspect = func(Spec) error { return failure(3, "ingress missing") }
	c.inspectRecovery = func(Spec) error { return nil } // device identity is still known
	if e := c.Apply(); e == nil {
		t.Fatal("active apply ignored missing ingress")
	}
	if e := c.Recover(); e != nil {
		t.Fatal("cannot recover after ingress disappeared", e)
	}
	if r.table || r.rule || r.route {
		t.Fatal("recovery left resources")
	}
	c.inspectRecovery = func(Spec) error { return failure(3, "wrong device") }
	if e := c.Recover(); routing.ExitCode(e) != 3 {
		t.Fatal("identity gate bypassed", e)
	}
}
