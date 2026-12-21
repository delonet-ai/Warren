package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

// A host observes the barrier on stdout, saves the witness off-device, then
// resets the lab machine. This executable never reboots or touches real routes.
// The cases share a filesystem: fsync in one may make another rename durable.
type resetWitness struct {
	Dir, Phase, Step, Before, After, Base, Target string
}

func TestJournalResetMatrix(t *testing.T) {
	mode := os.Getenv("WARREN_W3_RESET_MATRIX")
	if mode == "" {
		t.Skip("manual lab reset with a separate host observer")
	}
	if mode != "arm" && mode != "verify" {
		t.Fatal("unknown reset mode")
	}
	root := os.TempDir()
	if !filepath.IsAbs(root) || root != filepath.Clean(root) || filepath.Base(root) != "w3-reset-matrix" || privateDirectory(root) != nil {
		t.Fatal("use a dedicated private w3-reset-matrix TMPDIR")
	}
	phases := []string{"prepared", "guarded", "switching", "verifying", "committed", "rolling_back", "rolled_back", "recovering", "recovered"}
	count := len(phases) * len(writeBoundaries)
	if mode == "verify" {
		var rows []resetWitness
		if err := json.NewDecoder(os.Stdin).Decode(&rows); err != nil || len(rows) != count {
			t.Fatal("incomplete off-device witness", err)
		}
		expected := make(map[[2]string]bool, count)
		for _, phase := range phases {
			for _, step := range writeBoundaries {
				expected[[2]string{phase, step}] = true
			}
		}
		seen := map[string]bool{}
		fixture := regexp.MustCompile(`^TestJournalResetMatrix[0-9]+/[0-9]+$`)
		for _, w := range rows {
			key := [2]string{w.Phase, w.Step}
			if !expected[key] {
				t.Fatal("unknown or duplicate case")
			}
			delete(expected, key)
			dir := filepath.Join(root, w.Dir)
			if seen[w.Dir] || !fixture.MatchString(w.Dir) || privateDirectory(filepath.Dir(dir)) != nil || privateDirectory(dir) != nil {
				t.Fatal("invalid case path")
			}
			seen[w.Dir] = true
		}
		for _, w := range rows {
			t.Run(w.Phase+"/"+w.Step, func(t *testing.T) { verifyReset(t, root, w) })
		}
		return
	}
	barrier := make(chan resetWitness, count)
	failed := make(chan error, count)
	for _, phase := range phases {
		for _, step := range writeBoundaries {
			s, in, _, base := committed(t)
			in.ExpectedRevision = 1
			next := stage(t, s, in)
			dir := filepath.Dir(s.root)
			// testing.T.TempDir creates numbered children using the caller's umask.
			if err := os.Chmod(dir, 0700); err != nil {
				t.Fatal(err)
			}
			relative, err := filepath.Rel(root, dir)
			if err != nil || !filepath.IsLocal(relative) {
				t.Fatal("unexpected fixture directory", err)
			}
			b := &diskBackend{path: filepath.Join(dir, "kernel.json")}
			if err = writeFile(b.path, encode(kernelShadow{Running: base.ID, Capture: true}), 0600); err != nil {
				t.Fatal(err)
			}
			for d := dir; ; d = filepath.Dir(d) {
				if err = syncDir(d); err != nil {
					t.Fatal(err)
				}
				if d == root {
					break
				}
			}
			if phase == "rolling_back" || phase == "rolled_back" {
				b.failProbe = next.ID
			}
			w := resetWitness{Dir: relative, Phase: phase, Step: step, Base: base.ID, Target: next.ID}
			s.writeStep = func(at string, r Record) error {
				if recordPhase(r) != phase {
					return nil
				}
				if at == "created" {
					prev, err := s.read()
					if err != nil {
						return err
					}
					w.Before = digest(encode(prev))
					w.After = digest(encode(r))
				}
				if at == step {
					barrier <- w
					for {
						time.Sleep(time.Hour)
					}
				}
				return nil
			}
			go func() {
				c := NewCoordinator(s, b)
				if phase == "recovering" || phase == "recovered" {
					failed <- c.Recover(2)
				} else {
					failed <- c.Apply(2)
				}
			}()
		}
	}
	rows := make([]resetWitness, 0, count)
	for len(rows) < count {
		select {
		case w := <-barrier:
			rows = append(rows, w)
		case err := <-failed:
			t.Fatal("did not reach reset boundary", err)
		}
	}
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("W3_RESET_READY %s\n", data)
	for {
		time.Sleep(time.Hour)
	}
}

func verifyReset(t *testing.T, root string, w resetWitness) {
	dir := filepath.Join(root, w.Dir)
	s, err := Open(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatal(err)
	}
	before, err := s.read()
	if err != nil {
		t.Fatal(err)
	}
	hash := digest(encode(before))
	published := hash == w.After
	if !published && hash != w.Before {
		t.Fatal("journal is neither complete permitted record")
	}
	if w.Step != "renamed" && published != (w.Step == "directory-synced") {
		t.Fatal("wrong record survived")
	}
	if before.Desired != w.Target {
		t.Fatal("unexpected generation")
	}
	for _, id := range []string{w.Base, w.Target} {
		if err = s.Verify(id); err != nil {
			t.Fatal(err)
		}
	}
	outcome, active, enabled := "rolled_back", w.Base, true
	if (w.Phase == "prepared" || w.Phase == "recovering") && !published {
		outcome = "committed"
	}
	if w.Phase == "committed" && published {
		outcome, active = "committed", w.Target
	}
	if w.Phase == "recovered" || w.Phase == "recovering" && published {
		outcome, enabled = "recovered", false
	}
	b := &diskBackend{path: filepath.Join(dir, "kernel.json")}
	if err = NewCoordinator(s, b).Reconcile(); err != nil {
		t.Fatal(err)
	}
	r, err := s.read()
	if err != nil || r.Last == nil || r.Last.Result != outcome || r.Pending != nil || r.Active != active || r.Enabled != enabled {
		t.Fatal("inconsistent recovery", err)
	}
	if before.Pending != nil {
		if before.Pending.ID != r.Last.ID {
			t.Fatal("lost pending operation")
		}
	} else if before.Last == nil || before.Last.ID != r.Last.ID {
		t.Fatal("replaced final outcome")
	}
	k, err := b.load()
	want, protection := kernelShadow{}, "disabled"
	if enabled {
		want, protection = kernelShadow{Running: active, Capture: true}, "active"
	}
	if err != nil || k != want || r.Protection != protection {
		t.Fatal("platform model disagrees with journal", err)
	}
	t.Logf("published=%t outcome=%s", published, outcome)
}
