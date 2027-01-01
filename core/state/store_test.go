package state

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"warren/core/routing"
)

func fixture(t *testing.T) (*Store, Input) {
	t.Helper()
	base := t.TempDir()
	m, e := routing.ReadModel("../../docs/warren-next/examples/routing-policy.json")
	if e != nil {
		t.Fatal(e)
	}
	prepared, e := routing.Load(m, "../../docs/warren-next/examples/lists")
	if e != nil {
		t.Fatal(e)
	}
	credentials := map[string]routing.Credential{}
	short := "0123456789abcdef"
	for _, ep := range m.Endpoints {
		credentials[ep.CredentialRef] = routing.Credential{SchemaVersion: 1, UUID: "deadc0de-1234-4234-8234-123456789abc", ServerName: "origin.example.test", PublicKey: strings.Repeat("A", 43), ShortID: &short, Fingerprint: "chrome", Flow: "xtls-rprx-vision", PacketEncoding: "xudp"}
	}
	_, files, e := routing.Compile(prepared, credentials, nil)
	if e != nil {
		t.Fatal(e)
	}
	bundle := filepath.Join(base, "bundle")
	if e = routing.WriteBundle(bundle, files); e != nil {
		t.Fatal(e)
	}
	engine := filepath.Join(base, "engine")
	if e = os.WriteFile(engine, []byte("public-engine-fixture"), 0700); e != nil {
		t.Fatal(e)
	}
	store, e := Init(filepath.Join(base, "store"))
	if e != nil {
		t.Fatal(e)
	}
	return store, Input{Bundle: bundle, Engine: engine, EngineSHA256: digest([]byte("public-engine-fixture")), EngineBuild: "test-pinned-build"}
}
func stage(t *testing.T, s *Store, in Input) Generation {
	t.Helper()
	g, e := s.Stage(in)
	if e != nil {
		t.Fatal(e)
	}
	return g
}
func TestPersistentStagePrivateAndSharedEngine(t *testing.T) {
	s, in := fixture(t)
	a := stage(t, s, in)
	in.ExpectedRevision = 1
	b := stage(t, s, in)
	if a.ID == b.ID || a.CredentialRevision == b.CredentialRevision || b.Revision != 2 {
		t.Fatal("IDs/revisions not independently assigned")
	}
	left, _ := os.Stat(filepath.Join(s.root, "generations", a.ID, "bin/mihomo"))
	right, _ := os.Stat(filepath.Join(s.root, "generations", b.ID, "bin/mihomo"))
	if !os.SameFile(left, right) {
		t.Fatal("engine duplicated instead of hardlinked")
	}
	reopened, e := Open(s.root)
	if e != nil {
		t.Fatal(e)
	}
	if e = reopened.Verify(a.ID); e != nil {
		t.Fatal(e)
	}
	if e = reopened.Verify(b.ID); e != nil {
		t.Fatal(e)
	}
	status, e := reopened.Status()
	if e != nil {
		t.Fatal(e)
	}
	if status.Record.Revision != 2 || status.Record.Desired != b.ID || status.Record.Active != "" || status.ReadyToApply || status.RuntimeVerified {
		t.Fatal("stage claimed live routing")
	}
	text, _ := json.Marshal([]any{a, b, status})
	yaml, _ := os.ReadFile(filepath.Join(in.Bundle, "mihomo.yaml"))
	for _, secret := range []string{"deadc0de-1234-4234-8234-123456789abc", digest(yaml), "artifact_sha256"} {
		if strings.Contains(string(text), secret) {
			t.Fatal("private data exposed")
		}
	}
	_ = filepath.WalkDir(s.root, func(path string, d os.DirEntry, e error) error {
		if e != nil {
			t.Fatal(e)
		}
		st, e := d.Info()
		if e != nil {
			t.Fatal(e)
		}
		if st.Mode().Perm()&0077 != 0 {
			t.Fatal("public private-store path", path)
		}
		return nil
	})
}
func TestRevisionLockTamperAndSchemaGuards(t *testing.T) {
	s, in := fixture(t)
	g := stage(t, s, in)
	if _, e := s.Stage(in); routing.ExitCode(e) != 3 {
		t.Fatal("stale revision accepted", e)
	}
	other, e := Open(s.root)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.locked(func() error {
		if e := other.locked(func() error { t.Fatal("concurrent writer entered"); return nil }); routing.ExitCode(e) != 3 {
			t.Fatal(e)
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(s.root, "generations", g.ID, "engine/mihomo.yaml"), []byte("tampered"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = s.Verify(g.ID); routing.ExitCode(e) != 2 {
		t.Fatal("tampered generation accepted", e)
	}
	r, e := s.read()
	if e != nil {
		t.Fatal(e)
	}
	r.Version = 99
	if e = os.WriteFile(filepath.Join(s.root, "state.json"), encode(r), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Status(); routing.ExitCode(e) != 2 {
		t.Fatal("unsupported state accepted", e)
	}
}
func TestSymlinksAndModifiedBundleRejected(t *testing.T) {
	for _, kind := range []string{"root", "file", "manifest", "engine", "lock"} {
		t.Run(kind, func(t *testing.T) {
			s, in := fixture(t)
			switch kind {
			case "root":
				link := s.root + "-alias"
				if e := os.Symlink(s.root, link); e != nil {
					t.Fatal(e)
				}
				if _, e := Open(link); e == nil {
					t.Fatal("symlink root accepted")
				}
				return
			case "file":
				p := filepath.Join(in.Bundle, "model.json")
				data, _ := os.ReadFile(p)
				target := p + ".original"
				_ = os.WriteFile(target, data, 0600)
				_ = os.Remove(p)
				_ = os.Symlink(target, p)
			case "manifest":
				p := filepath.Join(in.Bundle, "manifest.json")
				data, _ := os.ReadFile(p)
				var m compilerManifest
				_ = json.Unmarshal(data, &m)
				m.Files["../../outside"] = digest([]byte("x"))
				_ = os.WriteFile(p, encode(m), 0600)
			case "engine":
				_ = os.WriteFile(in.Engine, []byte("wrong engine"), 0700)
			case "lock":
				_ = os.Symlink(in.Engine, filepath.Join(s.root, "operation.lock"))
			}
			if _, e := s.Stage(in); e == nil {
				t.Fatal("unsafe input accepted")
			}
			r, e := s.read()
			if e != nil || r.Revision != 0 {
				t.Fatal("rejected input changed desired state")
			}
		})
	}
}
func TestUncertainStateWriteMustBeReopened(t *testing.T) {
	s, in := fixture(t)
	s.afterWrite = func() error { return errors.New("simulated directory sync loss") }
	if _, e := s.Stage(in); routing.ExitCode(e) != 5 {
		t.Fatal("uncertain save claimed success", e)
	}
	reopened, e := Open(s.root)
	if e != nil {
		t.Fatal(e)
	}
	r, e := reopened.read()
	if e != nil {
		t.Fatal(e)
	}
	if r.Revision != 1 || r.Active != "" {
		t.Fatal("partially published generation treated as committed")
	}
	if e = reopened.Verify(r.Desired); e != nil {
		t.Fatal(e)
	}
	if _, e = reopened.Stage(in); routing.ExitCode(e) != 3 {
		t.Fatal("blind retry overwrote revision", e)
	}
}
func TestPruneKeepsActivePreviousDesiredAndJournal(t *testing.T) {
	s, in := fixture(t)
	a := stage(t, s, in)
	in.ExpectedRevision = 1
	b := stage(t, s, in)
	in.ExpectedRevision = 2
	c := stage(t, s, in)
	in.ExpectedRevision = 3
	d := stage(t, s, in)
	r, _ := s.read()
	r.Enabled = true
	r.Protection = "hold"
	r.Active = b.ID
	r.Previous = a.ID
	r.Pending = &Journal{ID: strings.Repeat("a", 32), Kind: "apply", Target: d.ID, Base: b.ID, Phase: "switching"}
	if e := s.save(&r); e != nil {
		t.Fatal(e)
	}
	removed, e := s.Prune()
	if e != nil {
		t.Fatal(e)
	}
	if len(removed) != 1 || removed[0] != c.ID {
		t.Fatal("deleted a protected generation", removed)
	}
	for _, g := range []Generation{a, b, d} {
		if e := s.Verify(g.ID); e != nil {
			t.Fatal(e)
		}
	}
}

func TestOrphanPublicationIsNotAdoptedAndForeignDataNotPruned(t *testing.T) {
	s, in := fixture(t)
	before, _ := s.read()
	g := stage(t, s, in)
	if e := s.save(&before); e != nil {
		t.Fatal(e)
	} // generation published; state publication lost
	reopened, e := Open(s.root)
	if e != nil {
		t.Fatal(e)
	}
	status, e := reopened.Status()
	if e != nil {
		t.Fatal(e)
	}
	if status.Record.Desired != "" || status.Record.Active != "" {
		t.Fatal("orphan auto-adopted")
	}
	m, e := s.generation(g.ID, before.Installation)
	if e != nil {
		t.Fatal(e)
	}
	m.Installation = strings.Repeat("f", 32)
	if e = os.WriteFile(filepath.Join(s.root, "generations", g.ID, "generation.json"), encode(m), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = reopened.Prune(); routing.ExitCode(e) != 3 {
		t.Fatal("foreign generation deleted", e)
	}
	if _, e = os.Stat(filepath.Join(s.root, "generations", g.ID)); e != nil {
		t.Fatal("foreign generation missing")
	}
}

func TestRetirePreviousAfterHopRestore(t *testing.T) {
	s, in := fixture(t)
	base := stage(t, s, in)
	in.ExpectedRevision = 1
	hop := stage(t, s, in)
	r, _ := s.read()
	r.Enabled = true
	r.Protection = "active"
	r.Active, r.Previous = hop.ID, base.ID
	if err := s.save(&r); err != nil {
		t.Fatal(err)
	}
	restored, err := s.StagePrevious(base.ID, r.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.RetirePrevious(restored.ID, hop.ID, base.ID); err == nil {
		t.Fatal("retired before activation")
	}
	r, _ = s.read()
	r.Active, r.Previous = restored.ID, hop.ID
	if err = s.save(&r); err != nil {
		t.Fatal(err)
	}
	if err = s.RetirePrevious(restored.ID, base.ID, hop.ID); err == nil {
		t.Fatal("retired wrong generation")
	}
	if err = s.RetirePrevious(restored.ID, hop.ID, base.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.StagePrevious(hop.ID, r.Revision); err == nil {
		t.Fatal("revived a withdrawn path")
	}
}

func TestHopFailedActivationAndCheckpoint(t *testing.T) {
	s, in := fixture(t)
	base := stage(t, s, in)
	r, _ := s.read()
	r.Active = base.ID
	r.Protection = "active"
	r.Enabled = true
	if e := s.save(&r); e != nil {
		t.Fatal(e)
	}
	in.ExpectedRevision = 1
	in.BeforePublish = func(string) error { return fault(4, "simulated write failure") }
	if _, e := s.Stage(in); e == nil {
		t.Fatal("checkpoint failed open")
	}
	r, _ = s.read()
	if r.Desired != base.ID || r.Revision != 1 {
		t.Fatal("changed before checkpoint")
	}
	var checkpoint string
	in.BeforePublish = func(id string) error { checkpoint = id; return nil }
	candidate := stage(t, s, in)
	if checkpoint != candidate.ID {
		t.Fatal("missing intent")
	}
	r, _ = s.read()
	if _, e := s.StageRestore(base.ID, strings.Repeat("b", 32), r.Revision, r.Sequence, in.BeforePublish); e == nil {
		t.Fatal("discarded unrelated desired")
	}
	restored, e := s.StageRestore(base.ID, candidate.ID, r.Revision, r.Sequence, in.BeforePublish)
	if e != nil || checkpoint != restored.ID {
		t.Fatal(e)
	}
	r, _ = s.read()
	if r.Active != base.ID || r.Desired != restored.ID || r.Revision != 3 {
		t.Fatal("failed activation recovery")
	}
	r.Previous, r.Active = r.Active, r.Desired
	if err := s.save(&r); err != nil {
		t.Fatal(err)
	}
	if err := s.RetirePrevious(r.Active, candidate.ID, base.ID); err != nil {
		t.Fatal(err)
	}
	if r, err := s.read(); err != nil || r.Previous != base.ID {
		t.Fatal("removed safe base")
	}
}
