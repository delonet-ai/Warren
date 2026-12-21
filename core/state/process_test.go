package state

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"warren/core/routing"
)

var writeBoundaries = []string{"created", "written", "file-synced", "closed", "renamed", "directory-synced"}

// The simulated kernel lives outside the killed process. It makes an accidental
// restart with an empty in-memory backend unable to hide a mismatched route.
// It does not model power loss, real packet forwarding or filesystem firmware.
type kernelShadow struct {
	Running string
	Hold    bool
	Capture bool
}

type diskBackend struct {
	path      string
	failProbe string
}

func (b *diskBackend) load() (kernelShadow, error) {
	var k kernelShadow
	data, e := os.ReadFile(b.path)
	if e == nil {
		e = json.Unmarshal(data, &k)
	}
	return k, e
}
func (b *diskBackend) change(fn func(*kernelShadow) error) error {
	k, e := b.load()
	if e != nil {
		return e
	}
	if e = fn(&k); e != nil {
		return e
	}
	if e = writeFile(b.path+".next", encode(k), 0600); e != nil {
		return e
	}
	if e = os.Rename(b.path+".next", b.path); e != nil {
		return e
	}
	return syncDir(filepath.Dir(b.path))
}
func (b *diskBackend) Check(View) error { return nil }
func (b *diskBackend) Hold() error {
	return b.change(func(k *kernelShadow) error { k.Hold = true; k.Capture = false; return nil })
}
func (b *diskBackend) Activate(v View) error {
	return b.change(func(k *kernelShadow) error {
		if !k.Hold || k.Capture {
			return errors.New("switch without hold")
		}
		k.Running = v.ID
		return nil
	})
}
func (b *diskBackend) Probe(v View) error {
	return b.change(func(k *kernelShadow) error {
		if k.Running != v.ID || v.ID == b.failProbe {
			return errors.New("probe failed")
		}
		k.Hold = false
		k.Capture = true
		return nil
	})
}
func (b *diskBackend) Disable() error {
	return b.change(func(k *kernelShadow) error { *k = kernelShadow{}; return nil })
}

func recordPhase(r Record) string {
	if r.Pending != nil {
		return r.Pending.Phase
	}
	if r.Last != nil {
		return r.Last.Result
	}
	return ""
}

// Only the test executable understands these variables; no runtime CLI, config
// or environment hook can interrupt a production writer.
func TestStateKillHelper(t *testing.T) {
	if os.Getenv("WARREN_STATE_KILL_HELPER") != "1" {
		return
	}
	s, e := Open(os.Getenv("WARREN_STATE_KILL_ROOT"))
	if e != nil {
		t.Fatal(e)
	}
	b := &diskBackend{path: filepath.Join(filepath.Dir(s.root), "kernel.json")}
	r, e := s.read()
	if e != nil {
		t.Fatal(e)
	}
	if os.Getenv("WARREN_STATE_KILL_OPERATION") == "rollback" {
		b.failProbe = r.Desired
	}
	s.writeStep = func(step string, r Record) error {
		if step == os.Getenv("WARREN_STATE_KILL_STEP") && recordPhase(r) == os.Getenv("WARREN_STATE_KILL_PHASE") {
			fmt.Println("CUT")
			// Wait for the parent to kill us. Unlike panic, SIGKILL does not run
			// Store's temporary-file cleanup or flock-release defers.
			for {
				time.Sleep(time.Hour)
			}
		}
		return nil
	}
	c := NewCoordinator(s, b)
	if os.Getenv("WARREN_STATE_KILL_OPERATION") == "recover" {
		e = c.Recover(r.Revision)
	} else {
		e = c.Apply(r.Revision)
	}
	t.Fatal("cut not reached", e)
}

func killAtWrite(t *testing.T, s *Store, operation, phase, step string) {
	t.Helper()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.Command(exe, "-test.run=^TestStateKillHelper$")
	cmd.Env = append(os.Environ(), "WARREN_STATE_KILL_HELPER=1", "WARREN_STATE_KILL_ROOT="+s.root,
		"WARREN_STATE_KILL_OPERATION="+operation, "WARREN_STATE_KILL_PHASE="+phase, "WARREN_STATE_KILL_STEP="+step)
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		t.Fatal(e)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	ready := make(chan bool, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		ready <- scanner.Scan() && scanner.Text() == "CUT"
	}()
	select {
	case ok := <-ready:
		if !ok {
			t.Fatal("child did not reach selected write boundary")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("child write boundary timed out")
	}
	if e = cmd.Process.Kill(); e != nil {
		t.Fatal(e)
	}
	e = cmd.Wait()
	var exit *exec.ExitError
	if !errors.As(e, &exit) {
		t.Fatal("child was not killed", e)
	}
	w, ok := exit.Sys().(syscall.WaitStatus)
	if !ok || !w.Signaled() || w.Signal() != syscall.SIGKILL {
		t.Fatal("child did not exit by SIGKILL")
	}
	if stderr.Len() != 0 {
		t.Fatal("child unexpectedly wrote diagnostics")
	}
}

func TestSIGKILLAtJournalWriteBoundaries(t *testing.T) {
	for _, scenario := range []struct {
		operation string
		phases    []string
	}{
		{"apply", []string{"prepared", "guarded", "switching", "verifying", "committed"}},
		{"rollback", []string{"rolling_back", "rolled_back"}},
		{"recover", []string{"recovering", "recovered"}},
	} {
		for _, phase := range scenario.phases {
			for _, step := range writeBoundaries {
				t.Run(scenario.operation+"/"+phase+"/"+step, func(t *testing.T) {
					s, in, _, old := committed(t)
					in.ExpectedRevision = 1
					next := stage(t, s, in)
					b := &diskBackend{path: filepath.Join(filepath.Dir(s.root), "kernel.json")}
					if e := writeFile(b.path, encode(kernelShadow{Running: old.ID, Capture: true}), 0600); e != nil {
						t.Fatal(e)
					}
					killAtWrite(t, s, scenario.operation, phase, step)
					reopened, e := Open(s.root)
					if e != nil {
						t.Fatal(e)
					}
					before, e := reopened.read()
					if e != nil {
						t.Fatal("partial state was published", e)
					}
					published := step == "renamed" || step == "directory-synced"
					if published && recordPhase(before) != phase {
						t.Fatal("published journal phase lost")
					}
					if !published && recordPhase(before) == phase {
						t.Fatal("unpublished journal phase adopted")
					}
					// A killed writer leaves one private orphan before rename.
					orphans, e := filepath.Glob(filepath.Join(s.root, "state-*.tmp"))
					if e != nil || len(orphans) != map[bool]int{true: 0, false: 1}[published] {
						t.Fatal("unexpected orphan cleanup after SIGKILL")
					}
					for _, path := range orphans {
						info, e := os.Stat(path)
						if e != nil || info.Mode().Perm() != 0600 {
							t.Fatal("orphan is not private")
						}
					}
					if e = NewCoordinator(reopened, b).Reconcile(); e != nil {
						t.Fatal("lock survived killed writer or reconciliation failed", e)
					}
					r, e := reopened.read()
					if e != nil {
						t.Fatal(e)
					}
					want, result, enabled := old.ID, "rolled_back", true
					if scenario.operation == "apply" && phase == "prepared" && !published {
						result = "committed" // old generation; intent never published
					}
					if scenario.operation == "apply" && phase == "committed" && published {
						want, result = next.ID, "committed"
					}
					if scenario.operation == "recover" {
						if phase == "recovering" && !published {
							result = "committed" // no durable user intent to disable
						} else {
							result, enabled = "recovered", false
						}
					}
					k, e := b.load()
					if e != nil || r.Active != want || r.Pending != nil || r.Last == nil || r.Last.Result != result || r.Enabled != enabled {
						t.Fatal("wrong durable recovery outcome")
					}
					if enabled && (k.Running != want || !k.Capture || k.Hold || r.Protection != "active") {
						t.Fatal("journal and surviving backend disagree")
					}
					if !enabled && (k.Running != "" || k.Capture || k.Hold || r.Protection != "disabled") {
						t.Fatal("explicit recovery did not disable backend")
					}
				})
			}
		}
	}
}

func TestUncertainIntentHoldsBeforeReturning(t *testing.T) {
	for _, recoverIntent := range []bool{false, true} {
		for _, step := range writeBoundaries {
			t.Run(strconv.FormatBool(recoverIntent)+"/"+step, func(t *testing.T) {
				s, in, b, old := committed(t)
				in.ExpectedRevision = 1
				stage(t, s, in)
				b.guard = false
				s.writeStep = func(at string, _ Record) error {
					if at == step {
						return errors.New("private raw storage failure")
					}
					return nil
				}
				c := NewCoordinator(s, b)
				var e error
				if recoverIntent {
					e = c.Recover(2)
				} else {
					e = c.Apply(2)
				}
				published := step == "renamed" || step == "directory-synced"
				wantCode := 4
				if published {
					wantCode = 5
				}
				if e == nil || routing.ExitCode(e) != wantCode || strings.Contains(e.Error(), "private raw") || b.guard != published || b.running != old.ID {
					t.Fatal("uncertain intent returned without conservative hold", e)
				}
				r, e := s.read()
				if e != nil || (r.Pending != nil) != published {
					t.Fatal("error misclassified published intent")
				}
			})
		}
	}
}
