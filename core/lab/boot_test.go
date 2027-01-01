package lab

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"warren/core/routing"
	"warren/core/state"
)

// Leave the durable STOP intent in place on either side of platform teardown.
type interruptedDisable struct {
	admittedFake
	after bool
}

func (b interruptedDisable) Disable() error {
	if b.after {
		if e := b.PersistentBackend.Disable(); e != nil {
			return e
		}
	}
	return errors.New("interrupted before recovered record")
}

func TestSupervisorResumesExplicitRecovery(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		after, wan, unavailable bool
	}{
		{"offline", false, false, false},
		{"no_wan_inventory", false, false, true},
		{"after_disable", true, true, false},
		{"after_disable_offline", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, r, _ := bootFixture(t)
			if e := p.EnableBoot(s, 1); e != nil {
				t.Fatal(e)
			}
			c := state.NewCoordinator(s, interruptedDisable{admittedFake{p}, tc.after})
			if e := c.Recover(1); routing.ExitCode(e) != 5 {
				t.Fatalf("expected interrupted recovery: %v", e)
			}
			before, e := s.Status()
			if e != nil || before.Record.Pending == nil || before.Record.Pending.Kind != "recover" {
				t.Fatalf("lost recovery intent: %v", e)
			}
			if !r.coreEnabled {
				t.Fatal("supervisor autostart removed before recovery was durable")
			}
			r.wan, r.wanUnavailable = tc.wan, tc.unavailable
			if tc.after && r.table {
				t.Fatal("fixture did not reach teardown")
			}
			var loop supervisorState
			if e = p.superviseStep(s, &loop, time.Now()); e != nil {
				t.Fatal(e)
			}
			snap, e := s.Status()
			if e != nil {
				t.Fatal(e)
			}
			rec := snap.Record
			if rec.Enabled || rec.Pending != nil || rec.Protection != "disabled" || rec.Last == nil || rec.Last.ID != before.Record.Pending.ID || rec.Last.Result != "recovered" || rec.Sequence != before.Record.Sequence+1 {
				t.Fatalf("did not finish original recovery: %+v", rec)
			}
			boot, e := p.readBoot()
			if e != nil || boot.Phase != "disarmed" || r.coreEnabled || r.engine != nil || r.rule || r.route || r.table || r.starts != 1 {
				t.Fatalf("platform not restored: %v", e)
			}
		})
	}
}

func TestSupervisorRetriesOnlyFinalCleanupAfterRecovered(t *testing.T) {
	s, p, r, _ := bootFixture(t)
	if e := p.EnableBoot(s, 1); e != nil {
		t.Fatal(e)
	}
	r.failCoreDisable = true
	if e := state.NewCoordinator(s, admittedFake{p}).Recover(1); routing.ExitCode(e) != 5 {
		t.Fatalf("missing cleanup failure: %v", e)
	}
	before, e := s.Status()
	if e != nil || before.Record.Enabled || before.Record.Pending != nil || before.Record.Last.Result != "recovered" || !r.coreEnabled || r.table {
		t.Fatalf("cleanup ran before recovered was saved: %+v, %v", before.Record, e)
	}
	status, e := p.RuntimeStatus(s)
	if e != nil || status.(map[string]any)["core_disable_pending"] != true {
		t.Fatal("hidden cleanup failure", e)
	}
	r.failCoreDisable = false
	r.wanUnavailable = true
	// Retrying Disable instead of just cleanup would touch the network again.
	p.c.inspectRecovery = func(Spec) error { t.Fatal("unexpected second teardown"); return nil }
	if e = p.superviseStep(s, &supervisorState{}, time.Now()); e != nil {
		t.Fatal(e)
	}
	after, e := s.Status()
	if e != nil || r.coreEnabled || after.Record.Sequence != before.Record.Sequence || after.Record.Last.ID != before.Record.Last.ID {
		t.Fatalf("did not finish cleanup without journal rewrite: %v", e)
	}
	status, e = p.RuntimeStatus(s)
	if e != nil || status.(map[string]any)["core_disable_pending"] != false {
		t.Fatal("stale cleanup status", e)
	}
}

func TestPendingRecoveryWaitsForFirewallButNotWAN(t *testing.T) {
	s, p, r, _ := bootFixture(t)
	if e := p.EnableBoot(s, 1); e != nil {
		t.Fatal(e)
	}
	r.wanUnavailable = true
	r.firewallDown = true
	marker := filepath.Join(filepath.Dir(p.work), "firewall.stopped")
	if e := os.WriteFile(marker, []byte("stopped\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := state.NewCoordinator(s, admittedFake{p}).Recover(1); routing.ExitCode(e) != 5 {
		t.Fatal("recover released forwarding without fw4", e)
	}
	first, e := s.Status()
	if e != nil || first.Record.Pending == nil {
		t.Fatal("missing intent", e)
	}
	var loop supervisorState
	if e = p.superviseStep(s, &loop, time.Now()); e != nil {
		t.Fatal(e)
	}
	if v, e := p.readSys(forwardingKeys[0]); e != nil || v != "0" || !r.firewallDown || !r.table || r.capture || !r.coreEnabled {
		t.Fatal("explicit firewall stop not respected", e)
	}
	if e = os.Remove(marker); e != nil {
		t.Fatal(e)
	}
	if e = p.superviseStep(s, &loop, time.Now()); e != nil || r.firewallDown {
		t.Fatal("fw4 was not repaired", e)
	}
	if e = p.superviseStep(s, &loop, time.Now()); e != nil {
		t.Fatal(e)
	}
	last, e := s.Status()
	if e != nil || last.Record.Enabled || last.Record.Last.ID != first.Record.Pending.ID || last.Record.Last.Result != "recovered" || r.coreEnabled || r.table {
		t.Fatal("did not complete recovery after fw4 returned", e)
	}
}

func bootFixture(t *testing.T) (*state.Store, *PersistentBackend, *persistentRunner, state.Generation) {
	t.Helper()
	s, in, p, r := persistentFixture(t)
	p.systemRoot = t.TempDir()
	if e := os.MkdirAll(p.system("/etc/rc.d"), 0755); e != nil {
		t.Fatal(e)
	}
	files := map[string]string{"/etc/sysctl.conf": "# Original settings\n", "/etc/init.d/sysctl": "for CONF in /etc/sysctl.d/*.conf /etc/sysctl.conf; do :; done\n", "/sbin/netifd": "pinned netifd", "/sbin/fw4": "pinned fw4", bootGuardInit: "guard init", bootCoreInit: "core init", firewallInit: "stop_service() {\n\tfw4 flush\n}\n", firewallStop: "stop helper"}
	for _, key := range forwardingKeys {
		v := "1"
		if strings.HasSuffix(key, "accept_redirects") {
			v = "0"
		}
		files["/proc/sys/"+key] = v + "\n"
	}
	for path, body := range files {
		target := p.system(path)
		if e := os.MkdirAll(filepath.Dir(target), 0755); e != nil {
			t.Fatal(e)
		}
		mode := os.FileMode(0644)
		if path == firewallInit {
			mode = 0755
		}
		if e := os.WriteFile(target, []byte(body), mode); e != nil {
			t.Fatal(e)
		}
		// Model OpenWrt's file permissions even under a restrictive build umask.
		if e := os.Chmod(target, mode); e != nil {
			t.Fatal(e)
		}
	}
	g, e := s.Stage(in)
	if e != nil {
		t.Fatal(e)
	}
	if e = state.NewCoordinator(s, admittedFake{p}).Apply(1); e != nil {
		t.Fatal(e)
	}
	return s, p, r, g
}
func TestBootEnableIsDurableOwnedAndRecoveryRestoresOriginal(t *testing.T) {
	s, p, r, _ := bootFixture(t)
	original, _ := os.ReadFile(p.system("/etc/sysctl.conf"))
	if e := p.EnableBoot(s, 0); routing.ExitCode(e) != 3 {
		t.Fatal("stale boot enable admitted", e)
	}
	if _, e := os.Stat(p.bootPath("manifest.json")); !os.IsNotExist(e) {
		t.Fatal("stale boot enable wrote files")
	}
	if e := p.EnableBoot(s, 1); e != nil {
		t.Fatal(e)
	}
	boot, e := p.readBoot()
	if e != nil || boot.Phase != "armed" {
		t.Fatal("boot enable not durable", e)
	}
	if e = p.checkBootFiles(boot); e != nil {
		t.Fatal(e)
	}
	if e = p.EnableBoot(s, 1); e != nil {
		t.Fatal("idempotent enable", e)
	}
	after, _ := os.ReadFile(p.system("/etc/sysctl.conf"))
	if bytes.Count(after, []byte("# BEGIN WARREN W3")) != 1 {
		t.Fatal("duplicated owned block")
	}
	if e = p.fallback(); e != nil {
		t.Fatal(e)
	}
	if v, _ := p.readSys(forwardingKeys[0]); v != "0" {
		t.Fatal("kernel fallback not closed")
	}
	// A missing guard must never permit restoring forwarding from a stale record.
	r.table = false
	if e = p.releaseFallback(boot); e == nil {
		t.Fatal("forwarding opened without guard")
	}
	if v, _ := p.readSys(forwardingKeys[0]); v != "0" {
		t.Fatal("missing guard released fallback")
	}
	if e = p.Hold(); e != nil {
		t.Fatal(e)
	}
	if e = p.releaseFallback(boot); e != nil {
		t.Fatal(e)
	}
	if e = state.NewCoordinator(s, admittedFake{p}).Recover(1); e != nil {
		t.Fatal(e)
	}
	current, _ := os.ReadFile(p.system("/etc/sysctl.conf"))
	if !bytes.Equal(original, current) {
		t.Fatal("original sysctl not restored")
	}
	if _, e = os.Stat(p.system(bootInclude)); !os.IsNotExist(e) {
		t.Fatal("owned include survived recovery")
	}
	boot, e = p.readBoot()
	if e != nil || boot.Phase != "disarmed" {
		t.Fatal("recovery did not disarm boot", e)
	}
	if r.table {
		t.Fatal("recover left guard")
	}
	if e = p.fallbackWhileOwned(s); e != nil {
		t.Fatal(e)
	}
	if v, _ := p.readSys(forwardingKeys[0]); v != "1" {
		t.Fatal("stale supervisor error closed forwarding after recover")
	}
}
func TestBootDriftAndInterruptedPreparingDoNotOverwriteForeignFiles(t *testing.T) {
	s, p, _, _ := bootFixture(t)
	if e := p.EnableBoot(s, 1); e != nil {
		t.Fatal(e)
	}
	boot, _ := p.readBoot()
	boot.Phase = "preparing"
	if e := p.saveBoot(boot); e != nil {
		t.Fatal(e)
	}
	if e := p.EnableBoot(s, 1); e != nil {
		t.Fatal("preparing not resumable", e)
	}
	foreign := []byte("# Later administrator edit\n")
	if e := os.WriteFile(p.system("/etc/sysctl.conf"), foreign, 0644); e != nil {
		t.Fatal(e)
	}
	if e := state.NewCoordinator(s, admittedFake{p}).Recover(1); e == nil {
		t.Fatal("recovery overwrote foreign sysctl")
	}
	current, _ := os.ReadFile(p.system("/etc/sysctl.conf"))
	if !bytes.Equal(current, foreign) {
		t.Fatal("foreign edit lost")
	}
	ss, _ := s.Status()
	if ss.Record.Pending == nil || ss.Record.Pending.Kind != "recover" {
		t.Fatal("failed recovery lost intent")
	}
	// Restore only the test-owned block, then finish the explicit recovery.
	if e := os.WriteFile(p.system("/etc/sysctl.conf"), bootSysctl([]byte(boot.Before), boot.Installation), 0644); e != nil {
		t.Fatal(e)
	}
	if e := state.NewCoordinator(s, admittedFake{p}).Reconcile(); e != nil {
		t.Fatal(e)
	}
}
func TestSupervisorHealthyProbesDoNotWriteAndWANFailureHolds(t *testing.T) {
	s, p, r, g := bootFixture(t)
	if e := p.EnableBoot(s, 1); e != nil {
		t.Fatal(e)
	}
	// Re-enable capture in the mock kernel after EnableBoot's Hold.
	r.capture = true
	loop := supervisorState{initialized: true, generation: g.ID, pid: 12345}
	ss, _ := s.Status()
	sequence := ss.Record.Sequence
	for i := 0; i < 5; i++ {
		if e := p.superviseStep(s, &loop, time.Unix(int64(i+100), 0)); e != nil {
			t.Fatal(e)
		}
	}
	ss, _ = s.Status()
	if ss.Record.Sequence != sequence || r.starts != 1 {
		t.Fatal("healthy poll wrote/restarted runtime")
	}
	r.wan = false
	if e := p.superviseStep(s, &loop, time.Unix(110, 0)); e != nil {
		t.Fatal(e)
	}
	if r.capture || !r.table {
		t.Fatal("WAN down did not hold")
	}
	ss, _ = s.Status()
	if ss.Record.Sequence != sequence {
		t.Fatal("WAN hold wrote journal")
	}
	// The artificial engine cannot pass native admission; reconnect must degrade
	// safely rather than silently accept the old metadata as live readiness.
	r.wan = true
	if e := p.superviseStep(s, &loop, time.Unix(111, 0)); routing.ExitCode(e) != 5 {
		t.Fatal("failed reconnect did not degrade", e)
	}
	ss, _ = s.Status()
	if ss.Record.Protection != "hold" {
		t.Fatal("failed reconnect released guard")
	}
	seq := ss.Record.Sequence
	if e := p.superviseStep(s, &loop, time.Unix(112, 0)); e != nil {
		t.Fatal(e)
	}
	ss, _ = s.Status()
	if ss.Record.Sequence != seq {
		t.Fatal("backoff wrote a journal")
	}
}

func TestFailedFirewallBootIsRepairedButExplicitStopIsRespected(t *testing.T) {
	s, p, r, g := bootFixture(t)
	if e := p.EnableBoot(s, 1); e != nil {
		t.Fatal(e)
	}
	r.firewallDown = true
	loop := supervisorState{initialized: true, generation: g.ID, pid: 12345}
	if e := p.superviseStep(s, &loop, time.Unix(100, 0)); e != nil {
		t.Fatal(e)
	}
	if r.firewallDown {
		t.Fatal("missing fw4 without stop intent was not repaired")
	}
	if v, _ := p.readSys(forwardingKeys[0]); v != "0" {
		t.Fatal("repair opened forwarding before reconcile")
	}
	r.firewallDown = true
	marker := filepath.Join(filepath.Dir(p.work), "firewall.stopped")
	if e := os.WriteFile(marker, []byte("stopped\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := p.superviseStep(s, &loop, time.Unix(101, 0)); e != nil {
		t.Fatal(e)
	}
	if !r.firewallDown {
		t.Fatal("supervisor undid explicit firewall stop")
	}
}

func TestProbeExitAllowlistIsStrictAndKeepsLegacyBinding(t *testing.T) {
	_, _, p, _ := persistentFixture(t)
	if e := p.acceptExit(p.binding.ExpectedIPv4); e != nil {
		t.Fatal("legacy single exit", e)
	}
	p.binding.ExpectedIPv4 = ""
	p.binding.ExpectedIPv4s = []string{"203.0.113.1", "203.0.113.2"}
	for _, ip := range p.binding.ExpectedIPv4s {
		if e := p.acceptExit(ip); e != nil {
			t.Fatal("allowed balancing exit rejected", e)
		}
	}
	if e := p.acceptExit("198.51.100.9"); e == nil {
		t.Fatal("unknown exit admitted")
	}
	for _, values := range [][]string{nil, {"203.0.113.1", "203.0.113.1"}, {"192.168.0.1"}} {
		p.binding.ExpectedIPv4s = values
		if _, e := p.binding.expectedExits(); e == nil {
			t.Fatal("invalid allowlist admitted")
		}
	}
	p.binding.ExpectedIPv4 = "203.0.113.1"
	p.binding.ExpectedIPv4s = []string{"203.0.113.2"}
	if _, e := p.binding.expectedExits(); e == nil {
		t.Fatal("ambiguous binding admitted")
	}
}

func TestSupervisorSkipsStaleHoldAfterApply(t *testing.T) {
	s, p, r, _ := bootFixture(t)
	if err := p.EnableBoot(s, 1); err != nil {
		t.Fatal(err)
	}
	r.capture = true
	snap, err := s.Status()
	if err != nil {
		t.Fatal(err)
	}
	boot, err := p.readBoot()
	if err != nil {
		t.Fatal(err)
	}
	observed := snap.Record
	observed.Sequence--
	if err := p.prepareReconcile(s, boot, observed); routing.ExitCode(err) != 3 || !r.capture {
		t.Fatal("stale supervisor interrupted a newer generation", err)
	}
	if err := p.prepareReconcile(s, boot, snap.Record); err != nil || r.capture {
		t.Fatal("fresh hold failed", err)
	}
}

func TestRollbackVerificationBoundToOperationGenerationAndPID(t *testing.T) {
	s, p, r, g := bootFixture(t)
	snap, e := s.Status()
	if e != nil {
		t.Fatal(e)
	}
	record := snap.Record
	record.Last = &state.Outcome{ID: strings.Repeat("a", 32), Result: "rolled_back"}
	obs := observer{Generation: g.ID, PID: r.engine.PID}
	if p.verifiedRollback(record, obs) {
		t.Fatal("trusted missing receipt")
	}
	if e = p.Probe(state.View{Generation: g, RollbackID: record.Last.ID}); e != nil {
		t.Fatal(e)
	}
	if !p.verifiedRollback(record, obs) {
		t.Fatal("missed confirmed rollback")
	}
	obs.PID++
	if p.verifiedRollback(record, obs) {
		t.Fatal("engine restart reused a probe")
	}
	obs.PID--
	obs.Generation = strings.Repeat("c", 32)
	if p.verifiedRollback(record, obs) {
		t.Fatal("another generation reused a probe")
	}
	obs.Generation = g.ID
	record.Last.ID = strings.Repeat("b", 32)
	if p.verifiedRollback(record, obs) {
		t.Fatal("stale operation accepted")
	}
	record.Last.ID = strings.Repeat("a", 32)
	record.Last.Result = "committed"
	if p.verifiedRollback(record, obs) {
		t.Fatal("non-rollback accepted")
	}
}

func TestAWGRepairAfterFirewallReturnsWithoutWAN(t *testing.T) {
	s, p, r, g := bootFixture(t)
	if err := p.EnableBoot(s, 1); err != nil {
		t.Fatal(err)
	}
	r.wan = false
	requests := make(chan bool, 1)
	loop := supervisorState{initialized: true, generation: g.ID, pid: 12345, repairAWG: requests}
	for i, tc := range []struct{ down, qos, want bool }{
		{true, true, false}, {false, true, true}, {false, true, false}, {true, false, false},
		{false, false, true}, {false, false, true}, {false, true, true}, {false, true, false},
		// An independent tc/IFB loss cannot be inferred from the nft inventory.
		{false, true, false}, {false, true, false}, {false, true, false}, {false, true, true},
	} {
		r.firewallDown, r.qosTable = tc.down, tc.qos
		if err := p.superviseStep(s, &loop, time.Unix(int64(100+i), 0)); err != nil {
			t.Fatal(err)
		}
		select {
		case present := <-requests:
			if !tc.want || present != tc.qos {
				t.Fatalf("unwanted repair at %d", i)
			}
		default:
			if tc.want {
				t.Fatalf("missing repair at %d", i)
			}
		}
		if v, _ := p.readSys(forwardingKeys[0]); v != "0" {
			t.Fatal("forwarding reopened without WAN")
		}
	}
}

func TestFirewallReloadPreservesLiveEngine(t *testing.T) {
	s, p, r, g := bootFixture(t)
	if err := p.EnableBoot(s, 1); err != nil {
		t.Fatal(err)
	}
	loop := supervisorState{initialized: true, generation: g.ID, pid: 12345}
	before, _ := s.Status()
	for i := 0; i < 3; i++ {
		r.capture = false
		if err := p.superviseStep(s, &loop, time.Unix(int64(i+100), 0)); err != nil {
			t.Fatal(err)
		}
		after, _ := s.Status()
		if !r.capture || r.starts != 1 || after.Record.Sequence != before.Record.Sequence || loop.pid != 12345 {
			t.Fatalf("unexpected full recovery: capture=%t starts=%d", r.capture, r.starts)
		}
	}
}

func TestFirewallReloadRejectsDrift(t *testing.T) {
	for _, test := range []string{"stop", "wan", "pid", "dns", "cache", "route", "offload", "stale", "guard", "partial", "forwarding", "after"} {
		t.Run(test, func(t *testing.T) {
			s, p, r, _ := bootFixture(t)
			if err := p.EnableBoot(s, 1); err != nil {
				t.Fatal(err)
			}
			boot, _ := p.readBoot()
			ss, _ := s.Status()
			pid := 12345
			r.capture = false
			switch test {
			case "stop":
				if err := os.WriteFile(filepath.Join(filepath.Dir(p.work), "firewall.stopped"), []byte("stop"), 0600); err != nil {
					t.Fatal(err)
				}
			case "wan":
				r.wan = false
			case "pid":
				pid++
			case "dns", "after":
				p.probeDNS = func(state.View, bool) error {
					if test == "dns" || r.capture {
						return errors.New("DNS unavailable")
					}
					return nil
				}
			case "cache":
				if err := os.Remove(filepath.Join(p.work, ss.Record.Active, "cache.db")); err != nil {
					t.Fatal(err)
				}
			case "route":
				r.route = false
			case "offload":
				r.kernelOffload = true
			case "stale":
				ss.Record.Sequence++
			case "partial":
				r.capture = true
				r.drift = "missing-dns"
				if _, ok := p.restoreCapture(s, boot, ss.Record, pid); ok {
					t.Fatal("partial capture accepted")
				}
				return
			case "guard":
				r.drift = "missing-guard"
			case "forwarding":
				if err := p.writeSys(forwardingKeys[0], "0"); err != nil {
					t.Fatal(err)
				}
			}
			if _, ok := p.restoreCapture(s, boot, ss.Record, pid); ok || r.capture || r.starts != 1 {
				t.Fatal("unexpected hot repair")
			}
		})
	}
}
