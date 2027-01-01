package state

import "testing"

func TestFinishRotationLocksRollbackTarget(t *testing.T) {
	s, in := fixture(t)
	base := stage(t, s, in)
	in.ExpectedRevision = 1
	old := stage(t, s, in)
	in.ExpectedRevision = 2
	next := stage(t, s, in)
	r, _ := s.read()
	r.Enabled = true
	r.Protection = "active"
	r.Active, r.Previous = next.ID, old.ID
	if err := s.save(&r); err != nil {
		t.Fatal(err)
	}
	if s.FinishRotation(old.ID, next.ID, base.ID) == nil || s.FinishRotation(next.ID, old.ID, old.ID) == nil {
		t.Fatal("invalid predecessor accepted")
	}
	for i := 0; i < 2; i++ {
		if err := s.FinishRotation(next.ID, old.ID, base.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.StagePrevious(old.ID, r.Revision); err == nil {
		t.Fatal("revoked keys can still be restored")
	}
	if _, err := s.StagePrevious(base.ID, r.Revision); err != nil {
		t.Fatal(err)
	}
}

func TestRevocationBeforeSSH(t *testing.T) {
	s, in := fixture(t)
	base := stage(t, s, in)
	in.ExpectedRevision = 1
	active := stage(t, s, in)
	r, _ := s.read()
	r.Enabled = true
	r.Protection = "active"
	r.Active = active.ID
	r.Previous = base.ID
	if err := s.save(&r); err != nil {
		t.Fatal(err)
	}
	if s.Quarantine(base.ID, func() error { return nil }) == nil {
		t.Fatal("revoked unrelated version")
	}
	if err := s.Quarantine(active.ID, func() error {
		if !s.Revoked(active.ID) {
			t.Fatal("not persisted before close")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	in.ExpectedRevision = 2
	if _, err := s.Stage(in); err == nil {
		t.Fatal("copied revoked path")
	}
	restored, e := s.StagePrevious(base.ID, 2)
	if e != nil {
		t.Fatal(e)
	}
	r, _ = s.read()
	r.Active = restored.ID
	r.Previous = active.ID
	if e = s.save(&r); e != nil {
		t.Fatal(e)
	}
	if _, e = s.StagePrevious(active.ID, 3); e == nil {
		t.Fatal("restored revoked path")
	}
}
