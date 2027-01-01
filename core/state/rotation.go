package state

import (
	"os"
	"path/filepath"
)

// FinishRotation replaces the single undo target only while the exact
// reviewed pair of generations is still live. The older baseline predates
// both versions of the rotated service. Never revive the retired version.
func (s *Store) FinishRotation(active, previous, baseline string) error {
	return s.locked(func() error {
		bad := fault(3, "Изменилась привязка отката при замене ключей")
		r, err := s.read()
		if err != nil {
			return err
		}
		if previous == baseline || previous == active || !idPattern.MatchString(active) || !idPattern.MatchString(previous) || !idPattern.MatchString(baseline) || r.Pending != nil || !r.Enabled || r.Protection != "active" || r.Active != active || r.Desired != active || (r.Previous != previous && r.Previous != baseline) {
			return bad
		}
		a, e := s.generation(active, r.Installation)
		if e != nil {
			return bad
		}
		b, e := s.generation(baseline, r.Installation)
		if e != nil || b.Revision >= a.Revision {
			return bad
		}
		if r.Previous == baseline {
			return nil
		}
		v, e := s.generation(previous, r.Installation)
		if e != nil || v.Revision >= a.Revision || v.Revision <= b.Revision {
			return bad
		}
		r.Previous = baseline
		return s.save(&r)
	})
}

// Revoked is scoped to a generation, never a group name in a later
// generation. An unreadable marker is treated as revoked.
func (s *Store) Revoked(id string) bool {
	if !idPattern.MatchString(id) {
		return false
	}
	_, err := os.Lstat(filepath.Join(s.root, "revoked-"+id))
	return !os.IsNotExist(err)
}

// Quarantine serializes emergency withdrawal with selector updates and
// staging. Persist the intent before closing sessions or attempting SSH.
func (s *Store) Quarantine(id string, closeGroup func() error) error {
	return s.WithRecord(func(r Record) error {
		if id == "" || id != r.Active || id != r.Desired || r.Pending != nil || !r.Enabled || closeGroup == nil {
			return fault(3, "Изменился активный путь")
		}
		path := filepath.Join(s.root, "revoked-"+id)
		if !s.Revoked(id) {
			f, e := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
			if e != nil {
				return e
			}
			e = f.Sync()
			c := f.Close()
			if e != nil || c != nil {
				return fault(4, "Не сохранён отзыв пути")
			}
		}
		d, e := os.Open(s.root)
		if e != nil {
			return e
		}
		defer d.Close()
		if e = d.Sync(); e != nil {
			return e
		}
		return closeGroup()
	})
}
