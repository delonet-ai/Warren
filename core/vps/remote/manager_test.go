package remote

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

type host struct {
	t      *testing.T
	home   string
	facts  Facts
	writes int
	lost   bool
	unit   []byte
}

func fixture(t *testing.T) *host {
	t.Helper()
	unit, e := os.ReadFile("../../../payload/warren-xray.service")
	if e != nil {
		t.Fatal(e)
	}
	return &host{t: t, home: t.TempDir(), unit: unit, facts: Facts{OS: "ubuntu", Release: "24.04", Arch: "x86_64", Free: 250, RAM: 200, State: "absent", XUI: "inactive", Bridge: "inactive", Xray: "inactive"}}
}
func (h *host) open() *manager {
	m := &manager{home: h.home, binding: "bound", dst: target{Node: "test", Managed: true}, call: h.call, archive: func(string) ([]byte, error) { return []byte("zip"), nil }}
	if e := m.load(); e != nil {
		h.t.Fatal(e)
	}
	return m
}
func (h *host) call(q request, archive []byte) (reply, error) {
	r := reply{Facts: h.facts, Files: map[string][]byte{}}
	switch q.Op {
	case "inspect":
	case "backup":
		if h.facts.State == "owned" {
			r.Files["managed"] = []byte("private")
			r.Files["unit"] = h.unit
		}
		if h.facts.PanelDB {
			r.Files["panel"] = []byte("panel-secret")
		}
	case "change":
		m := h.open()
		if m.log.Pending == "" || q.Owner != m.log.Owner || q.Old != h.facts.Port || (len(archive) > 0) != (q.Old == 0) {
			h.t.Fatal("missing durable intent or wrong input")
		}
		if q.Port == 3000 && q.Old == 3001 && string(q.Restore) != "private" {
			h.t.Fatal("missing restore")
		}
		h.writes++
		h.facts.Port = q.Port
		h.facts.State = "owned"
		h.facts.Version = "25.12.8"
		if q.Port == 0 {
			h.facts.State = "absent"
			h.facts.Version = ""
		}
		if h.lost {
			return reply{}, errSSH
		}
		r.Facts = h.facts
	default:
		h.t.Fatal(q.Op)
	}
	return r, nil
}
func (h *host) do(action, id string, port int, want error) Result {
	h.t.Helper()
	out, e := h.open().run(action, id, port)
	if e != want {
		h.t.Fatalf("%s: got %v want %v", action, e, want)
	}
	return out
}
func TestLostReplyRollbackAndStalePlans(t *testing.T) {
	h := fixture(t)
	first := h.do("prepare", "", 3000, nil).Operation.ID
	stale := h.do("prepare", "", 3001, nil).Operation.ID
	h.lost = true
	h.do("apply", first, 0, errSSH)
	if h.do("status", "", 0, nil).Operation.State != "applying" {
		t.Fatal("lost intent")
	}
	h.do("apply", first, 0, errStale)
	h.do("prepare", "", 3001, errConflict)
	good := h.facts
	h.facts.State = "foreign"
	h.do("resume", first, 0, errConflict)
	h.facts = good
	h.lost = false
	h.do("resume", first, 0, nil)
	h.do("apply", first, 0, nil)
	if h.writes != 1 {
		t.Fatal("duplicate")
	}
	second := h.do("prepare", "", 3001, nil).Operation.ID
	p := h.do("apply", second, 0, nil).Operation
	file := filepath.Join(h.home, "backup-"+p.Backup+".json")
	data, e := read(file, maxReply)
	if e != nil {
		t.Fatal(e)
	}
	h.do("rollback", first, 0, errStale)
	if os.WriteFile(file, []byte("changed"), 0600) != nil {
		t.Fatal("fixture")
	}
	h.do("rollback", second, 0, errBackup)
	if os.WriteFile(file, data, 0600) != nil {
		t.Fatal("fixture")
	}
	h.lost = true
	h.do("rollback", second, 0, errSSH)
	h.do("resume", second, 0, nil)
	h.lost = false
	h.do("rollback", first, 0, nil)
	h.do("rollback", first, 0, nil)
	h.do("apply", stale, 0, errStale)
	if h.facts.State != "absent" || h.writes != 4 {
		t.Fatal(h.writes)
	}
}
func TestFailClosed(t *testing.T) {
	h := fixture(t)
	initial := h.facts
	plan := h.do("prepare", "", 3000, nil).Operation.ID
	for _, edit := range []func(*Facts){
		func(f *Facts) { f.Release = "20.04" }, func(f *Facts) { f.Arch = "i386" }, func(f *Facts) { f.State = "foreign" },
		func(f *Facts) { f.RAM = 10 }, func(f *Facts) { f.Free = 50 }, func(f *Facts) { f.Busy = true },
		func(f *Facts) { f.XUI = "active" }, func(f *Facts) { f.BridgeConfig = true }, func(f *Facts) { f.Existing = true },
		func(f *Facts) { f.State = "owned"; f.Port = 3002; f.Version = "26.0" },
	} {
		h.facts = initial
		edit(&h.facts)
		h.do("prepare", "", 3000, errConflict)
		h.do("apply", plan, 0, errConflict)
	}
	m := h.open()
	m.dst.Managed = false
	h.facts = initial
	h.facts.PanelDB = true
	if _, e := m.run("prepare", "", 3000); e != errConflict {
		t.Fatal(e)
	}
	result, e := m.run("backup", "", 0)
	data, _ := json.Marshal(result)
	if e != nil || strings.Contains(string(data), "secret") || result.Files != 1 {
		t.Fatal("backup exposed")
	}
	m.binding = "different"
	if m.load() != errStale || h.writes != 0 {
		t.Fatal("changed identity")
	}
}
func TestControllerPinsAndLock(t *testing.T) {
	home, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	if os.Chmod(home, 0700) != nil || os.Mkdir(filepath.Join(home, ".ssh"), 0700) != nil {
		t.Fatal("fixture")
	}
	put := func(name string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"warren-vps.py", "warren-xray.service"} {
		b, err := os.ReadFile("../../../payload/" + name)
		if err != nil {
			t.Fatal(err)
		}
		put(name, b)
	}
	versions, _ := os.ReadFile("../../../lib/versions.sh")
	key := append([]byte("\x00\x00\x00\x0bssh-ed25519\x00\x00\x00\x20"), make([]byte, 32)...)
	hash := sha256.Sum256(key)
	dest := target{Node: "test", Address: "192.0.2.10", Pin: "SHA256:" + base64.RawStdEncoding.EncodeToString(hash[:])}
	data, _ := json.Marshal(dest)
	put("target.json", data)
	put("identity", []byte("fixture"))
	put(".ssh/known_hosts", []byte(dest.Address+" ssh-ed25519 "+base64.StdEncoding.EncodeToString(key)+"\n"))
	s := transport{home: home}
	if e = s.load(); e != nil {
		t.Fatal(e)
	}
	for _, pin := range archives {
		if !strings.Contains(string(versions), pin) || !strings.Contains(string(s.helper), pin) {
			t.Fatal("release drift")
		}
	}
	dir, e := os.Open(home)
	if e != nil {
		t.Fatal(e)
	}
	defer dir.Close()
	if syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		t.Fatal("lock")
	}
	if _, e = Run(home, "inspect", "", 0); e != errStale {
		t.Fatal("concurrent use")
	}
	put("xray.zip", []byte("wrong"))
	if _, e = s.archive("x86_64"); e != errArtifact {
		t.Fatal(e)
	}
	put("warren-vps.py", []byte("wrong"))
	if s.load() != errArtifact {
		t.Fatal("untrusted helper")
	}
	put(".ssh/known_hosts", []byte("wrong"))
	if s.load() != errTarget {
		t.Fatal("untrusted host")
	}
}

func TestResumeBeforeWriteAndInventory(t *testing.T) {
	h := fixture(t)
	plan := h.do("prepare", "", 3000, nil).Operation
	m := h.open()
	m.call = func(q request, b []byte) (reply, error) {
		if q.Op == "change" {
			return reply{}, errSSH
		}
		return h.call(q, b)
	}
	if _, err := m.run("apply", plan.ID, 0); err != errSSH || h.writes != 0 {
		t.Fatal(err)
	}
	h.do("resume", plan.ID, 0, nil)
	h.do("inspect", "", 0, nil)
	data, e := read(filepath.Join(h.home, "observed.json"), 8192)
	if e != nil || strings.Contains(string(data), m.log.Owner) || !strings.Contains(string(data), "observed_at") || h.writes != 1 {
		t.Fatal("bad inventory")
	}
	h.facts.State = "absent"
	h.facts.Port = 0
	h.facts.Version = ""
	h.do("prepare", "", 3001, errConflict)
}
