package recovery

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestTransferIntegrity(t *testing.T) {
	v := Vault{t.TempDir(), NewKey()}
	var names []string
	for _, kind := range []string{"router", "infra", "asset", "rights", "rights"} {
		n, e := v.Save(kind, []byte("private fixture "+kind))
		if e != nil {
			t.Fatal(e)
		}
		names = append(names, n)
	}
	var b bytes.Buffer
	if e := v.Pack(&b, names); e != nil {
		t.Fatal(e)
	}
	if bytes.Contains(b.Bytes(), []byte("private fixture")) || bytes.Contains(b.Bytes(), []byte(v.Key)) {
		t.Fatal("plaintext")
	}
	dst := Vault{t.TempDir(), v.Key}
	if name, e := dst.Unpack(bytes.NewReader(b.Bytes())); e != nil || name != names[0] {
		t.Fatal(name, e)
	}
	for _, n := range names {
		a, _ := os.ReadFile(filepath.Join(v.Dir, n))
		c, _ := os.ReadFile(filepath.Join(dst.Dir, n))
		if len(a) == 0 || !bytes.Equal(a, c) {
			t.Fatal(n)
		}
	}
	for _, kind := range []string{"wrong key", "header", "truncated", "corrupt", "extra", "existing"} {
		x := Vault{t.TempDir(), v.Key}
		data := bytes.Clone(b.Bytes())
		switch kind {
		case "wrong key":
			x.Key = NewKey()
		case "header":
			data[12] ^= 1
		case "truncated":
			data = data[:len(data)-1]
		case "corrupt":
			data[len(data)-1] ^= 1
		case "extra":
			data = append(data, 1)
		case "existing":
			x = dst
		}
		if _, e := x.Unpack(bytes.NewReader(data)); e == nil {
			t.Fatal(kind)
		}
	}
	if v.Pack(&b, []string{names[0], "../" + names[1]}) == nil || v.Pack(&b, []string{names[0], names[0]}) == nil {
		t.Fatal("invalid members")
	}
}
