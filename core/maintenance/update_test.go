package maintenance

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func fixture(t *testing.T) (Device, []byte) {
	t.Helper()
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	d := Device{root: root, boot: "first", now: 10, healthy: func(int) bool { return true }, reload: func(int) error { return nil }, reloadACL: func() error { return nil }}
	put := func(name string, data []byte) {
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, data, 0755); err != nil {
			t.Fatal(err)
		}
	}
	pub, priv, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	put(d.path(home+"/public"), pub)
	for path, src := range targets(2) {
		put(d.path(path), []byte("original"))
		data := []byte("new")
		if path == aclPath {
			data, e = os.ReadFile("../../luci-app-warren2/acl.json")
			if e != nil {
				t.Fatal(e)
			}
		}
		if path == corePath {
			data = make([]byte, 66)
			copy(data, "\x7fELF\x02\x01")
			data[18] = 183
		}
		put(d.path(src), data)
	}
	buf, err := Build(root, 2, "visit-1", 1, priv.Seed())
	if err != nil {
		t.Fatal(err)
	}
	put(d.path(upload), buf)
	return d, buf
}
func TestUpdateRecovery(t *testing.T) {
	for _, mode := range []string{"boot", "expired", "rollback", "start-failed", "changed", "confirm"} {
		t.Run(mode, func(t *testing.T) {
			d, buf := fixture(t)
			hash := digest(buf)
			if r := d.Run("inspect", ""); !r.OK || r.Hash != hash {
				t.Fatal(r)
			}
			if d.Run("apply", "stale").OK {
				t.Fatal("wrong hash")
			}
			if mode == "start-failed" {
				d.reload = func(int) error { return errors.New("failed") }
			}
			if r := d.Run("apply", hash); r.OK != (mode != "start-failed") {
				t.Fatal(r)
			}
			d.reload = func(int) error { return nil }
			if d.Run("confirm", "stale").OK {
				t.Fatal("wrong session")
			}
			switch mode {
			case "expired":
				d.now += trialSeconds
			case "boot":
				d.boot = "second"
			case "changed":
				if err := os.WriteFile(d.path(corePath), []byte("changed"), 0700); err != nil {
					t.Fatal(err)
				}
				if d.Run("confirm", hash).OK {
					t.Fatal("changed file")
				}
				d.now += trialSeconds
			case "rollback":
				if r := d.Run("rollback", hash); !r.OK {
					t.Fatal(r)
				}
			case "confirm":
				d.healthy = func(int) bool { return false }
				if d.Run("confirm", hash).OK {
					t.Fatal("unhealthy")
				}
				d.healthy = func(int) bool { return true }
				if r := d.Run("confirm", hash); !r.OK {
					t.Fatal(r)
				}
				d.now += trialSeconds
				if err := os.WriteFile(d.path(upload), buf, 0600); err != nil {
					t.Fatal(err)
				}
				if d.Run("inspect", "").OK {
					t.Fatal("replay")
				}
			case "start-failed":
				d.now += trialSeconds
			}
			if r := d.Run("tick", ""); !r.OK {
				t.Fatal(r)
			}
			if r := d.Run("status", ""); !r.OK || r.Trial != "" || (r.Number == 1) != (mode == "confirm") {
				t.Fatal(r)
			}
			for path, src := range targets(2) {
				want := []byte("original")
				if mode == "confirm" {
					want, _ = os.ReadFile(d.path(src))
				}
				if b, e := os.ReadFile(d.path(path)); e != nil || !bytes.Equal(b, want) {
					t.Fatal(path, e)
				}
			}
		})
	}
}
func TestRejectUpdate(t *testing.T) {
	d, b := fixture(t)
	if _, err := verify(b, make([]byte, 32)); err == nil {
		t.Fatal("wrong signer")
	}
	b[len(b)-1] ^= 1
	if err := os.WriteFile(d.path(upload), b, 0600); err != nil {
		t.Fatal(err)
	}
	if d.Run("inspect", "").OK || d.Run("apply", digest(b)).OK {
		t.Fatal("tampering")
	}
	if validPath(2, "/etc/config/network") || validPath(2, legacyPath) || validPath(2, corePath+"/../other") {
		t.Fatal("scope")
	}
}

func TestApplicationACL(t *testing.T) {
	d, buf := fixture(t)
	pub, _ := d.read(home+"/public", 32)
	b, e := verify(buf, pub)
	if e != nil || !validACL(b.Files[aclPath]) {
		t.Fatal("missing signed ACL", e)
	}
	for _, change := range [][2]string{
		{"warren-transfer/incoming", "*"}, {"upload", "exec"}, {"warren2\"", "warren_maint\""},
		{"luci-app-warren2", "luci-base"}, {`"cgi-io":`, `"cgi-io":["exec"],"cgi-io":`},
	} {
		data := bytes.Replace(b.Files[aclPath], []byte(change[0]), []byte(change[1]), 1)
		if validACL(data) {
			t.Fatal(change)
		}
	}
	if validPath(1, aclPath) || validPath(2, "/usr/share/rpcd/acl.d/luci-app-warren-maint.json") {
		t.Fatal("ACL scope")
	}
	delete(b.Files, aclPath)
	if !b.valid() {
		t.Fatal("offline compatibility")
	}
}
func TestACLReloadAndRecovery(t *testing.T) {
	for _, mode := range []string{"boot", "reload failure", "new file", "tamper"} {
		t.Run(mode, func(t *testing.T) {
			d, buf := fixture(t)
			if mode == "new file" {
				if err := os.Remove(d.path(aclPath)); err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			d.reloadACL = func() error {
				calls++
				if calls == 1 && mode == "reload failure" {
					return errors.New("rpcd")
				}
				return nil
			}
			hash := digest(buf)
			if d.Run("apply", hash).OK != (mode != "reload failure") {
				t.Fatal("apply")
			}
			if mode == "tamper" {
				if os.WriteFile(d.path(aclPath), []byte("{}"), 0644) != nil || d.Run("confirm", hash).OK {
					t.Fatal("tampering")
				}
			}
			if mode == "boot" {
				d.boot = "second"
			} else {
				d.now += 301
			}
			if !d.Run("tick", "").OK || calls != 2 {
				t.Fatal(calls)
			}
			data, err := d.read(aclPath, 8192)
			if mode == "new file" {
				if !os.IsNotExist(err) {
					t.Fatal("left new ACL")
				}
			} else if err != nil || string(data) != "original" {
				t.Fatal("old ACL lost")
			}
		})
	}
}
