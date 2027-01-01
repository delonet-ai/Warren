package lab

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"warren/core/recovery"
	"warren/core/routing"
	"warren/core/state"
)

func TestRestorePortableProfile(t *testing.T) {
	ed := feedEditor(t)
	raw, e := exportProfile(ed, 5)
	if e != nil {
		t.Fatal(e)
	}
	if e = VerifyProfile(raw); e != nil {
		t.Fatal(e)
	}
	board := ed.binding
	board.WANMAC = "02:00:00:00:00:09"
	next, e := compileRestore(raw, board)
	if e != nil {
		t.Fatal(e)
	}
	if next.sequence != 0 || next.binding.WANMAC != board.WANMAC || !bytes.Equal(pretty(next.plan.Model), pretty(ed.model)) {
		t.Fatal("bad new device state")
	}
	creds, e := routing.ReopenSplit(next.prepared, next.files["mihomo.yaml"], next.binding.LANIP, next.binding.PriorityGroup)
	if e != nil || !bytes.Equal(pretty(creds), pretty(ed.creds)) {
		t.Fatal("lost credentials")
	}
	board.LANIP = "192.0.2.2"
	if _, e = compileRestore(raw, board); e == nil {
		t.Fatal("incompatible LAN")
	}
	if e = VerifyProfile(bytes.Replace(raw, []byte(`"Version":1`), []byte(`"Version":2`), 1)); e == nil {
		t.Fatal("unknown schema")
	}
}
func TestOnlyRebindMatchingEndpoint(t *testing.T) {
	ed := feedEditor(t)
	before := ed.model.Endpoints[0]
	ed.model.Endpoints[1].Server = before.Server
	u := RestoredEntry{before.ID, before.Server, "203.0.113.77", before.Port}
	if ok, e := replaceAddresses(&ed.model, []RestoredEntry{u}); !ok || e != nil {
		t.Fatal(e)
	}
	if ed.model.Endpoints[1].Server != before.Server || ed.model.Endpoints[0].CredentialRef != before.CredentialRef {
		t.Fatal("neighbor changed")
	}
	if ok, e := replaceAddresses(&ed.model, []RestoredEntry{u}); ok || e != nil {
		t.Fatal("not idempotent")
	}
	u.Port++
	if _, e := replaceAddresses(&ed.model, []RestoredEntry{u}); e == nil {
		t.Fatal("unknown binding")
	}
}

// Run by the isolated Linux ARM64 clean-kit exercise, with the pinned engine.
func testNASRestore(t *testing.T, ed *editor, seq uint64, engine string) {
	dir := t.TempDir()
	if os.Chmod(dir, 0700) != nil {
		t.Fatal("private dir")
	}
	v := recovery.Vault{Dir: dir, Key: recovery.NewKey()}
	raw, e := exportProfile(ed, seq)
	if e != nil {
		t.Fatal(e)
	}
	name, e := v.Save("router", raw)
	if e != nil {
		t.Fatal(e)
	}
	raw, e = v.Read("router", name)
	if e != nil {
		t.Fatal(e)
	}
	board := ed.binding
	board.WANMAC = "02:00:00:00:00:84"
	restored, e := compileRestore(raw, board)
	if e != nil {
		t.Fatal(e)
	}
	root := filepath.Join(dir, "clean")
	g, e := restored.initialize(root, engine, strings.Repeat("b", 64), func(b Binding, tmp string, view state.View) error {
		backend := PersistentBackend{binding: b, root: tmp}
		work := filepath.Join(dir, "test")
		if err := backend.workspace(view, work); err != nil {
			return err
		}
		return exec.Command(engine, "-t", "-d", work, "-f", filepath.Join(work, "mihomo.yaml")).Run()
	})
	if e != nil {
		t.Fatal(e)
	}
	st, e := state.Open(root)
	if e != nil {
		t.Fatal(e)
	}
	snap, e := st.Status()
	if e != nil || snap.Record.Enabled || snap.Record.Desired != g.ID || snap.Record.Active != "" || st.Verify(g.ID) != nil {
		t.Fatal("not clean")
	}
}
