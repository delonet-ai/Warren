package lab

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"warren/core/routing"
	"warren/core/state"
)

// Manual test on an isolated, hardware-pinned R5S. The host prepares a
// duplicate of the active generation, supervises the run and restores STOCK.
// Change the first probe's allowlist in memory or inject a timeout. Every
// successful probe must still obtain a real HTTPS response via the engine.
func TestW3NativeExit(t *testing.T) {
	mode := os.Getenv("WARREN_W3_NATIVE_EXIT")
	if mode == "" {
		t.Skip("isolated R5S only")
	}
	if mode != "reject-first" && mode != "reject-both" && mode != "timeout-first" {
		t.Fatal("unknown exit test")
	}
	s, p, e := OpenPersistent(PersistentRoot)
	if e != nil {
		t.Fatal(e)
	}
	status, e := p.RuntimeStatus(s)
	if e != nil {
		t.Fatal(e)
	}
	d := status.(map[string]any)
	r := d["recorded_state"].(state.Record)
	if d["device_identity_mode"] != "hardware-pinned" || d["boot_protection_armed"] != false || d["engine_ready"] != true || d["capture_present"] != true || !r.Enabled || r.Pending != nil || r.Protection != "active" || r.Active == "" || r.Desired == r.Active || r.Desired != os.Getenv("WARREN_W3_EXIT_CANDIDATE") {
		t.Fatal("need confirmed active path and separately staged candidate")
	}
	for _, id := range []string{r.Active, r.Desired} {
		if e = s.Verify(id); e != nil {
			t.Fatal(e)
		}
	}
	manifest := func(id string) string {
		b, err := privateFile(filepath.Join(p.root, "generations", id, "engine", "manifest.json"), 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		return digest(b)
	}
	if manifest(r.Active) != manifest(r.Desired) {
		t.Fatal("candidate is not an exact clone")
	}
	if e = p.CheckExit(); e != nil {
		t.Fatal("baseline exit failed")
	}
	normal := *p
	wrong := normal
	wrong.binding.ExpectedIPv4 = "192.0.2.254"
	wrong.binding.ExpectedIPv4s = nil
	attempted, matched, restored := 0, 0, 0
	p.probeHTTP = func() error {
		x, err := p.engineInstance()
		if err != nil || x == nil || len(x.Command) < 3 {
			return errors.New("engine identity unavailable")
		}
		reject := false
		switch filepath.Base(x.Command[2]) {
		case r.Desired:
			attempted++
			if attempted == 1 {
				if mode == "timeout-first" {
					return context.DeadlineExceeded
				}
				reject = true
			}
		case r.Active:
			restored++
			reject = mode == "reject-both" && restored == 1
		default:
			return errors.New("unexpected generation")
		}
		if reject {
			probeErr := wrong.httpProbe()
			if errors.Is(probeErr, errUnexpectedExit) {
				matched++
			}
			return probeErr
		}
		return normal.httpProbe()
	}
	e = state.NewCoordinator(s, p).Apply(r.Revision)
	active, outcome, protection := r.Active, "rolled_back", "active"
	code, attempts, mismatches, rollbacks := 4, 1, 1, 1
	switch mode {
	case "reject-both":
		outcome, protection, code, mismatches = "degraded", "hold", 5, 2
	case "timeout-first":
		active, outcome = r.Desired, "committed"
		code, attempts, mismatches, rollbacks = 0, 2, 0, 0
	}
	gotCode := 0
	if e != nil {
		gotCode = routing.ExitCode(e)
	}
	if gotCode != code || attempted != attempts || matched != mismatches || restored != rollbacks {
		t.Fatalf("candidate attempts=%d mismatches=%d rollback attempts=%d code=%d", attempted, matched, restored, gotCode)
	}
	status, e = normal.RuntimeStatus(s)
	if e != nil {
		t.Fatal(e)
	}
	d = status.(map[string]any)
	after := d["recorded_state"].(state.Record)
	if !after.Enabled || after.Revision != r.Revision || after.Desired != r.Desired || after.Active != active || after.Last == nil || after.Last.Result != outcome || after.Pending != nil || after.Protection != protection || d["guard_present"] != true || d["capture_present"] != (protection == "active") {
		t.Fatal("journal or network state disagrees with expected outcome")
	}
	if protection == "active" && normal.CheckExit() != nil {
		t.Fatal("active path failed")
	}
	t.Logf("candidate attempts=%d mismatches=%d rollback attempts=%d", attempted, matched, restored)
}
