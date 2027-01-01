package state

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"warren/core/routing"
)

type fakeBackend struct {
	running                            string
	guard                              bool
	activations                        []string
	failCheck, failActivate, failProbe map[string]bool
	failHold, failDisable              bool
}

func backend() *fakeBackend {
	return &fakeBackend{failCheck: map[string]bool{}, failActivate: map[string]bool{}, failProbe: map[string]bool{}}
}
func (b *fakeBackend) Check(v View) error {
	if b.failCheck[v.ID] {
		return errors.New("check")
	}
	return nil
}
func (b *fakeBackend) Hold() error {
	if b.failHold {
		return errors.New("hold")
	}
	b.guard = true
	return nil
}
func (b *fakeBackend) Activate(v View) error {
	if !b.guard {
		panic("switch before independent guard")
	}
	b.activations = append(b.activations, v.ID)
	b.running = v.ID
	if b.failActivate[v.ID] {
		return errors.New("activate")
	}
	return nil
}
func (b *fakeBackend) Probe(v View) error {
	if b.running != v.ID || b.failProbe[v.ID] {
		return errors.New("post-check")
	}
	return nil
}
func (b *fakeBackend) Disable() error {
	if b.failDisable {
		return errors.New("disable")
	}
	b.guard = false
	b.running = ""
	return nil
}
func committed(t *testing.T) (*Store, Input, *fakeBackend, Generation) {
	t.Helper()
	s, in := fixture(t)
	a := stage(t, s, in)
	b := backend()
	if e := NewCoordinator(s, b).Apply(1); e != nil {
		t.Fatal(e)
	}
	return s, in, b, a
}
func TestCommitIdempotenceAndRollback(t *testing.T) {
	s, in, b, a := committed(t)
	manager := NewCoordinator(s, b)
	n := len(b.activations)
	if e := manager.Apply(1); e != nil {
		t.Fatal(e)
	}
	if len(b.activations) != n {
		t.Fatal("idempotent apply restarted backend")
	}
	in.ExpectedRevision = 1
	next := stage(t, s, in)
	b.failProbe[next.ID] = true
	if e := manager.Apply(1); routing.ExitCode(e) != 3 {
		t.Fatal("stale apply touched backend", e)
	}
	if e := manager.Apply(2); e == nil || routing.ExitCode(e) != 4 {
		t.Fatal("failed candidate became success", e)
	}
	r, _ := s.read()
	if r.Active != a.ID || r.Desired != next.ID || r.Pending != nil || r.Last.Result != "rolled_back" {
		t.Fatal("false commit after rollback")
	}
	delete(b.failProbe, next.ID)
	if e := manager.Apply(2); e != nil {
		t.Fatal(e)
	}
	r, _ = s.read()
	if r.Active != next.ID || r.Previous != a.ID || r.Last.Result != "committed" {
		t.Fatal("missing successful generation")
	}
}
func TestRestartAtEveryTransitionBoundary(t *testing.T) {
	for _, cut := range []string{"prepared", "guarded", "switching", "activated", "verifying", "checked", "committed"} {
		t.Run(cut, func(t *testing.T) {
			s, in, b, a := committed(t)
			in.ExpectedRevision = 1
			next := stage(t, s, in)
			manager := NewCoordinator(s, b)
			manager.cut = func(at string) {
				if at == cut {
					panic("process died")
				}
			}
			func() {
				defer func() {
					if recover() == nil {
						t.Fatal("cut not reached")
					}
				}()
				_ = manager.Apply(2)
			}()
			reopened, e := Open(s.root)
			if e != nil {
				t.Fatal(e)
			}
			if e = NewCoordinator(reopened, b).Reconcile(); e != nil {
				t.Fatal(e)
			}
			r, e := reopened.read()
			if e != nil {
				t.Fatal(e)
			}
			want := a.ID
			outcome := "rolled_back"
			if cut == "committed" {
				want = next.ID
				outcome = "committed"
			}
			if r.Active != want || b.running != want || r.Pending != nil || r.Last.Result != outcome {
				t.Fatalf("false recovery after %s: %+v", cut, r)
			}
		})
	}
}
func TestFailedFirstApplyAndDoubleFailureRemainGuarded(t *testing.T) {
	t.Run("first", func(t *testing.T) {
		s, in := fixture(t)
		g := stage(t, s, in)
		b := backend()
		b.failProbe[g.ID] = true
		if e := NewCoordinator(s, b).Apply(1); routing.ExitCode(e) != 5 {
			t.Fatal(e)
		}
		r, _ := s.read()
		if !b.guard || r.Active != "" || r.Protection != "hold" || r.Last.Result != "degraded" {
			t.Fatal("first failure released direct path")
		}
	})
	t.Run("both", func(t *testing.T) {
		s, in, b, a := committed(t)
		in.ExpectedRevision = 1
		next := stage(t, s, in)
		b.failProbe[next.ID] = true
		b.failActivate[a.ID] = true
		if e := NewCoordinator(s, b).Apply(2); routing.ExitCode(e) != 5 {
			t.Fatal(e)
		}
		r, _ := s.read()
		if !b.guard || r.Active != a.ID || r.Protection != "hold" || r.Last.Result != "degraded" {
			t.Fatal("double failure falsely committed or disabled")
		}
		if e := NewCoordinator(s, b).Reconcile(); routing.ExitCode(e) != 5 {
			t.Fatal("unrecoverable state became success", e)
		}
	})
	t.Run("hold-failure", func(t *testing.T) {
		s, in := fixture(t)
		stage(t, s, in)
		b := backend()
		b.failHold = true
		if e := NewCoordinator(s, b).Apply(1); routing.ExitCode(e) != 5 {
			t.Fatal(e)
		}
		r, _ := s.read()
		if r.Protection != "unknown" || len(b.activations) != 0 {
			t.Fatal("claimed guard or switched after hold failure")
		}
	})
}
func TestExplicitRecoverIntentSurvivesCrash(t *testing.T) {
	for _, cut := range []string{"recovering", "disabled"} {
		t.Run(cut, func(t *testing.T) {
			s, _, b, _ := committed(t)
			manager := NewCoordinator(s, b)
			manager.cut = func(at string) {
				if at == cut {
					panic("power interrupted")
				}
			}
			func() { defer func() { _ = recover() }(); _ = manager.Recover(1) }()
			reopened, _ := Open(s.root)
			if e := NewCoordinator(reopened, b).Reconcile(); e != nil {
				t.Fatal(e)
			}
			r, _ := reopened.read()
			if r.Enabled || b.guard || r.Pending != nil || r.Last.Result != "recovered" {
				t.Fatal("explicit recover intent lost")
			}
		})
	}
}

type finalizingBackend struct {
	*fakeBackend
	finished int
}

func (b *finalizingBackend) FinishRecovery() error {
	b.finished++
	return nil
}

func TestRecoveryFinalizationWaitsForDurableOutcome(t *testing.T) {
	for _, boundary := range []string{"file-synced", "renamed", "directory-synced"} {
		t.Run(boundary, func(t *testing.T) {
			s, _, base, _ := committed(t)
			b := &finalizingBackend{fakeBackend: base}
			var id string
			s.writeStep = func(step string, r Record) error {
				if r.Pending != nil {
					id = r.Pending.ID
				} else if step == boundary && r.Last.Result == "recovered" {
					return errors.New("interrupted final write")
				}
				return nil
			}
			if e := NewCoordinator(s, b).Recover(1); routing.ExitCode(e) != 5 || b.finished != 0 || id == "" {
				t.Fatalf("premature cleanup at %s: %v", boundary, e)
			}
			reopened, e := Open(s.root)
			if e != nil {
				t.Fatal(e)
			}
			c := NewCoordinator(reopened, b)
			if e = c.ResumeRecovery(id); e != nil {
				t.Fatal(e)
			}
			r, e := reopened.read()
			if e != nil || r.Enabled || r.Pending != nil || r.Last.ID != id || r.Last.Result != "recovered" || b.finished != 1 {
				t.Fatalf("recovery not finalized at %s: %v", boundary, e)
			}
			if e = c.Apply(1); e != nil {
				t.Fatal(e)
			}
			active, _ := reopened.read()
			if e = c.ResumeRecovery(id); routing.ExitCode(e) != 3 {
				t.Fatal("stale STOP accepted", e)
			}
			now, _ := reopened.read()
			if now.Sequence != active.Sequence || !now.Enabled || b.finished != 1 || b.running != active.Active {
				t.Fatal("stale recovery disturbed a newer apply")
			}
		})
	}
}
func TestCorruptionAndUncertainCommitCannotReleaseGuard(t *testing.T) {
	s, in, b, _ := committed(t)
	in.ExpectedRevision = 1
	next := stage(t, s, in)
	s.afterWrite = func() error {
		r, e := s.read()
		if e == nil && r.Active == next.ID {
			return errors.New("fsync")
		}
		return nil
	}
	if e := NewCoordinator(s, b).Apply(2); routing.ExitCode(e) != 5 {
		t.Fatal("uncertain commit was success", e)
	}
	if !b.guard {
		t.Fatal("uncertain commit unprotected")
	}
	s.afterWrite = nil
	if e := NewCoordinator(s, b).Reconcile(); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(s.root, "state.json"), []byte(`{"version":99}`), 0600); e != nil {
		t.Fatal(e)
	}
	if e := NewCoordinator(s, b).Reconcile(); routing.ExitCode(e) != 5 || !b.guard {
		t.Fatal("corrupt journal released protection", e)
	}
}
func TestJournalSchemaRejectsContradictions(t *testing.T) {
	s, _, _, a := committed(t)
	r, _ := s.read()
	r.Pending = &Journal{ID: strings.Repeat("b", 32), Kind: "apply", Target: a.ID, Base: a.ID, Phase: "invented"}
	if e := validateRecord(r); e == nil {
		t.Fatal("unknown journal phase accepted")
	}
	r.Pending.Phase = "prepared"
	r.Pending.Base = strings.Repeat("f", 32)
	if e := validateRecord(r); e == nil {
		t.Fatal("journal detached from committed base")
	}
}

func TestReconcileKeepsUncertainRollbackAsFailure(t *testing.T) {
	s, in, b, a := committed(t)
	in.ExpectedRevision = 1
	next := stage(t, s, in)
	r, _ := s.read()
	r.Enabled = true
	r.Protection = "hold"
	r.Pending = &Journal{ID: strings.Repeat("b", 32), Kind: "apply", Target: next.ID, Base: a.ID, Phase: "switching"}
	if e := s.save(&r); e != nil {
		t.Fatal(e)
	}
	s.afterWrite = func() error {
		fresh, e := s.read()
		if e == nil && fresh.Pending == nil && fresh.Last.Result == "rolled_back" {
			return errors.New("directory fsync")
		}
		return nil
	}
	if e := NewCoordinator(s, b).Reconcile(); routing.ExitCode(e) != 5 || !b.guard {
		t.Fatal("uncertain rollback was reported as successful reconciliation", e)
	}
}

func TestRestartDuringRollbackAndFailedExplicitRecover(t *testing.T) {
	for _, cut := range []string{"rolling_back", "previous_activated"} {
		t.Run(cut, func(t *testing.T) {
			s, in, b, a := committed(t)
			in.ExpectedRevision = 1
			next := stage(t, s, in)
			b.failProbe[next.ID] = true
			manager := NewCoordinator(s, b)
			manager.cut = func(at string) {
				if at == cut {
					panic("rollback interrupted")
				}
			}
			func() {
				defer func() {
					if recover() == nil {
						t.Fatal("cut not reached")
					}
				}()
				_ = manager.Apply(2)
			}()
			reopened, _ := Open(s.root)
			if e := NewCoordinator(reopened, b).Reconcile(); e != nil {
				t.Fatal(e)
			}
			r, _ := reopened.read()
			if r.Active != a.ID || r.Pending != nil || r.Last.Result != "rolled_back" {
				t.Fatal("interrupted rollback lost old generation")
			}
		})
	}
	s, _, b, _ := committed(t)
	b.failDisable = true
	if e := NewCoordinator(s, b).Recover(1); routing.ExitCode(e) != 5 {
		t.Fatal("failed explicit recovery claimed success", e)
	}
	r, _ := s.read()
	if r.Pending == nil || r.Pending.Kind != "recover" {
		t.Fatal("explicit recover intent lost")
	}
	b.failDisable = false
	if e := NewCoordinator(s, b).Reconcile(); e != nil {
		t.Fatal(e)
	}
	r, _ = s.read()
	if r.Enabled || r.Pending != nil {
		t.Fatal("explicit recovery not completed")
	}
}

func TestStagePreviousIsExplicitAndReversible(t *testing.T) {
	s, in, b, base := committed(t)
	c := NewCoordinator(s, b)
	in.ExpectedRevision = 1
	next := stage(t, s, in)
	if err := c.Apply(2); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id  string
		rev uint64
	}{{base.ID, 1}, {next.ID, 2}} {
		if _, err := s.StagePrevious(tc.id, tc.rev); routing.ExitCode(err) != 3 {
			t.Fatal("wrong selection", err)
		}
	}
	restore, err := s.StagePrevious(base.ID, 2)
	if err != nil || restore.Revision != 3 || restore.ID == base.ID || restore.ID == next.ID || b.running != next.ID {
		t.Fatal(restore, err)
	}
	if _, err = s.StagePrevious(base.ID, 3); routing.ExitCode(err) != 3 {
		t.Fatal("lost staged update", err)
	}
	if err = c.Apply(3); err != nil {
		t.Fatal(err)
	}
	r, err := s.read()
	if err != nil || r.Previous != next.ID || b.running != restore.ID || r.Active != restore.ID || r.Desired != r.Active {
		t.Fatal("lost rollback chain", err)
	}
}

func TestReviewedPolicyAndRollback(t *testing.T) {
	s, in, b, base := committed(t)
	c := NewCoordinator(s, b)
	in.ExpectedRevision = 1
	in.ExitPolicy = []byte(`{"general":["203.0.113.42"]}`)
	next := stage(t, s, in)
	r, _ := s.read()
	if c.ApplyReviewed(2, r.Sequence+1, next.ID) == nil || c.ApplyReviewed(2, r.Sequence, base.ID) == nil {
		t.Fatal("stale apply")
	}
	if e := c.ApplyReviewed(2, r.Sequence, next.ID); e != nil {
		t.Fatal(e)
	}
	old, e := s.StagePrevious(base.ID, 2)
	if e != nil {
		t.Fatal(e)
	}
	if policy, e := ExitPolicy(s.root, old.ID, r.Installation); e != nil || policy != nil {
		t.Fatal("legacy rollback", e)
	}
	if e = c.Apply(3); e != nil {
		t.Fatal(e)
	}
	back, e := s.StagePrevious(next.ID, 3)
	if e != nil {
		t.Fatal(e)
	}
	if policy, e := ExitPolicy(s.root, back.ID, r.Installation); e != nil || string(policy) != string(in.ExitPolicy) {
		t.Fatal("new rollback", e)
	}
	if e = os.WriteFile(filepath.Join(s.root, "generations", back.ID, "engine", "egress.json"), []byte("{}"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = ExitPolicy(s.root, back.ID, r.Installation); e == nil || s.Verify(back.ID) == nil || c.Apply(4) == nil {
		t.Fatal("tamper")
	}
}

type probeHistory struct {
	*fakeBackend
	rejoined []bool
}

func (b *probeHistory) Probe(v View) error {
	b.rejoined = append(b.rejoined, v.Rejoining)
	return b.fakeBackend.Probe(v)
}

func TestOnlyCommittedRestartDefersProbe(t *testing.T) {
	s, in := fixture(t)
	stage(t, s, in)
	b := &probeHistory{fakeBackend: backend()}
	manager := NewCoordinator(s, b)
	if err := manager.Apply(1); err != nil {
		t.Fatal(err)
	}
	b.running = ""
	if err := manager.Reconcile(); err != nil {
		t.Fatal(err)
	}
	in.ExpectedRevision = 1
	next := stage(t, s, in)
	b.failProbe[next.ID] = true
	if err := manager.Apply(2); routing.ExitCode(err) != 4 {
		t.Fatal(err)
	}
	if got := b.rejoined; len(got) != 4 || got[0] || !got[1] || got[2] || got[3] {
		t.Fatal("unexpected restart flag during apply, reboot, candidate or rollback", got)
	}
}
