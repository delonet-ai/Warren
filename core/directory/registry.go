// Package directory hands out already provisioned, personal VLESS endpoints.
// The public listener has no SSH credentials, Xray control, or owner API.
package directory

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"
)

const Port = "18443"
const Home = "/var/lib/warren-directory"

var Denied = errors.New("проверьте приглашение, срок, адрес и права устройства")
var idPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
var label = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

type Endpoint struct{ Name, Link, Exit string }
type Catalog struct {
	ID       string
	Revision uint64
	Exits    []Endpoint
}
type ticket struct {
	Address, ID  string
	Root, Secret []byte
}
type record struct {
	Catalog        Catalog
	Digest, Device string
	Until          int64
	Revoked        bool
}
type Store struct{ Root string }
type Admin struct {
	Action, ID string
	Exits      []Endpoint
}

func hash(b []byte) string { v := sha256.Sum256(b); return hex.EncodeToString(v[:]) }
func public(s string) bool {
	a, e := netip.ParseAddr(s)
	return e == nil && a.Is4() && a.IsGlobalUnicast() && !a.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(a) && !netip.MustParsePrefix("198.18.0.0/15").Contains(a) && a.As4()[0] != 0 && a.As4()[0] < 224
}
func (c Catalog) valid() bool {
	if !idPattern.MatchString(c.ID) || c.Revision == 0 || len(c.Exits) < 1 || len(c.Exits) > 16 {
		return false
	}
	seen := map[string]bool{}
	for _, x := range c.Exits {
		u, e := url.Parse(x.Link)
		if e != nil || !label.MatchString(x.Name) || seen[x.Name] || !public(x.Exit) || len(x.Link) > 2048 || u.Scheme != "vless" || u.User == nil || !public(u.Hostname()) || u.Port() == "" || u.Query().Get("security") != "reality" {
			return false
		}
		seen[x.Name] = true
	}
	return true
}
func write(dir, name string, b []byte) error {
	f, e := os.CreateTemp(dir, ".next-")
	if e != nil {
		return Denied
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	if f.Close() != nil || e != nil || os.Rename(f.Name(), filepath.Join(dir, name)) != nil {
		return Denied
	}
	d, e := os.Open(dir)
	if e != nil {
		return Denied
	}
	defer d.Close()
	return d.Sync()
}
func read(dir, name string, out any) error {
	p := filepath.Join(dir, name)
	st, e := os.Lstat(p)
	if e != nil {
		return e
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 128<<10 {
		return Denied
	}
	data, e := os.ReadFile(p)
	if e != nil || json.Unmarshal(data, out) != nil {
		return Denied
	}
	return nil
}
func lock(dir string) (*os.File, error) {
	st, e := os.Lstat(dir)
	if e != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, Denied
	}
	f, e := os.Open(dir)
	if e != nil {
		return nil, Denied
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX) != nil {
		f.Close()
		return nil, Denied
	}
	return f, nil
}

func (s Store) change(id string, fn func(*record) error) error {
	if !idPattern.MatchString(id) {
		return Denied
	}
	f, e := lock(s.Root)
	if e != nil {
		return e
	}
	defer f.Close()
	file := id + ".json"
	var r record
	e = read(s.Root, file, &r)
	if e != nil && !os.IsNotExist(e) || e == nil && (r.Catalog.ID != id || !r.Revoked && !r.Catalog.valid()) {
		return Denied
	}
	// Keep a separate high-water mark so restoring one old record cannot
	// revive a spent ticket or undo a withdrawal. A torn pair fails closed.
	before, _ := json.Marshal(r)
	var checkpoint string
	marker := id + ".head"
	err := read(s.Root, marker, &checkpoint)
	if os.IsNotExist(e) {
		if !os.IsNotExist(err) {
			return Denied
		}
	} else if err != nil || checkpoint != hash(before) {
		return Denied
	}
	if fn(&r) != nil || r.Catalog.ID != id {
		return Denied
	}
	raw, _ := json.Marshal(r)
	if bytes.Equal(before, raw) {
		return nil
	}
	head, _ := json.Marshal(hash(raw))
	if write(s.Root, marker, head) != nil {
		return Denied
	}
	return write(s.Root, file, raw)
}

// Manage is called locally by the owner over the existing SSH transport.
// Updating an active catalog preserves its device binding. A revoked ID
// can never be reissued.
func (s Store) Manage(a Admin, now time.Time) (string, error) {
	var code string
	e := s.change(a.ID, func(r *record) error {
		if r.Revoked && a.Action != "withdraw" {
			return Denied
		}
		switch a.Action {
		case "withdraw":
			r.Catalog.ID = a.ID
			r.Revoked = true
			r.Digest = ""
			r.Catalog.Exits = nil
			return nil
		case "issue":
			if r.Device != "" || r.Until > now.Unix() {
				return Denied
			}
			var identity identity
			if read(s.Root, "server", &identity) != nil {
				return Denied
			}
			t := ticket{identity.Address, a.ID, identity.Cert, make([]byte, 32)}
			rand.Read(t.Secret)
			r.Digest = hash(t.Secret)
			r.Until = now.Add(15 * time.Minute).Unix()
			raw, _ := json.Marshal(t)
			code = "W2." + base64.RawURLEncoding.EncodeToString(raw)
		case "update":
			if r.Device == "" {
				return Denied
			}
		default:
			return Denied
		}
		r.Catalog = Catalog{a.ID, r.Catalog.Revision + 1, a.Exits}
		if !r.Catalog.valid() {
			return Denied
		}
		return nil
	})
	if e != nil {
		return "", Denied
	}
	return code, nil
}

func (s Store) claim(id, device string, secret []byte, now time.Time) (Catalog, error) {
	var c Catalog
	if device == "" {
		return c, Denied
	}
	e := s.change(id, func(r *record) error {
		if r.Revoked || r.Catalog.ID == "" {
			return Denied
		}
		if r.Device == "" {
			if len(secret) != 32 || r.Digest != hash(secret) || now.Unix() >= r.Until {
				return Denied
			}
			r.Device = device
			r.Digest = ""
			r.Until = 0
		} else if r.Device != device {
			return Denied
		}
		c = r.Catalog
		return nil
	})
	if e != nil {
		return Catalog{}, Denied
	}
	return c, nil
}
