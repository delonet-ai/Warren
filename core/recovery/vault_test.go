package recovery

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestImmutableReadback(t *testing.T) {
	v := Vault{t.TempDir(), NewKey()}
	raw := bytes.Repeat([]byte("sensitive fixture"), 12345)
	name, e := v.Save("router", raw)
	if e != nil {
		t.Fatal(e)
	}
	check, e := v.Read("router", name)
	if e != nil || !bytes.Equal(check, raw) {
		t.Fatal("readback")
	}
	b, _ := os.ReadFile(filepath.Join(v.Dir, name))
	if bytes.Contains(b, []byte("sensitive fixture")) {
		t.Fatal("plaintext")
	}
	if _, e = (Vault{v.Dir, NewKey()}).Read("router", name); e == nil {
		t.Fatal("wrong key")
	}
	newer, e := v.Save("router", raw)
	if e != nil || newer == name {
		t.Fatal("version overwritten")
	}
	if _, e = v.open(newer, b); e == nil {
		t.Fatal("substituted")
	}
	b[len(b)-1] ^= 1
	if e = os.WriteFile(filepath.Join(v.Dir, newer), b, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = v.Read("router", newer); e == nil {
		t.Fatal("corrupt archive")
	}
	if _, e = v.Read("infra", name); e == nil {
		t.Fatal("kind changed")
	}
	if _, e = v.Read("router", "../"+name); e == nil {
		t.Fatal("traversal")
	}
	os.WriteFile(filepath.Join(v.Dir, ".pending-test"), b, 0600)
	if names, e := v.List("router"); e != nil || len(names) != 2 {
		t.Fatal("interrupted write published")
	}
	if _, e = v.Read("router", name); e != nil {
		t.Fatal("older lost")
	}
}
func TestLocalShare(t *testing.T) {
	s := Share{Host: "192.168.0.8", Folder: "Warren", User: "backup", Password: "test", Key: NewKey()}
	if !s.Valid() {
		t.Fatal("valid share")
	}
	for _, bad := range []string{"127.0.0.1", "example.invalid", "1.1.1.1", "192.168.0.1,vers=1"} {
		b := s
		b.Host = bad
		if b.Valid() {
			t.Fatal("unsafe host")
		}
	}
	for _, bad := range []string{"../folder", "dir/sub", "a,b", "\\\\nas", "disk\n"} {
		b := s
		b.Folder = bad
		if b.Valid() {
			t.Fatal("unsafe share")
		}
	}
	if ValidKey(strings.Repeat("a", 42)) {
		t.Fatal("short key")
	}
}

func TestExternalCollector(t *testing.T) {
	s := Share{Local: true, Key: NewKey()}
	if !s.Valid() {
		t.Fatal("local")
	}
	mixed := s
	mixed.Host = "192.168.0.2"
	if mixed.Valid() || (Share{Local: true}).Valid() {
		t.Fatal("ambiguous mode")
	}
	dir := filepath.Join(t.TempDir(), "archives")
	run := func(v Vault) error {
		n, e := v.Save("router", []byte("test"))
		if e != nil {
			return e
		}
		_, e = v.Read("router", n)
		return e
	}
	if e := withLocal(dir, s.Key, run); e != nil {
		t.Fatal(e)
	}
	link := dir + "-link"
	if e := os.Symlink(dir, link); e != nil {
		t.Fatal(e)
	}
	if e := withLocal(link, s.Key, run); e == nil {
		t.Fatal("symlink")
	}
	if e := os.Chmod(dir, 0755); e != nil {
		t.Fatal(e)
	}
	if e := withLocal(dir, s.Key, run); e == nil {
		t.Fatal("public directory")
	}
}
