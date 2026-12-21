package fakeip

import (
	"fmt"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/metacubex/bbolt"
	"github.com/metacubex/mihomo/component/profile/cachefile"
)

// Closing the DB without StoreState models loss of the engine's in-memory
// allocator on SIGKILL, after completed DNS allocations were committed.
func warrenPool(t *testing.T, path, prefix string) (*Pool, *bbolt.DB) {
	t.Helper()
	p, err := New(Options{IPNet: netip.MustParsePrefix(prefix), Size: 100})
	if err != nil {
		t.Fatal(err)
	}
	db, err := bbolt.Open(path, 0600, &bbolt.Options{Timeout: time.Second, NoStatistics: true})
	if err != nil {
		t.Fatal(err)
	}
	p.store = newCachefileStore(&cachefile.CacheFile{DB: db}, p.ipnet)
	p.restoreState()
	return p, db
}
func warrenMapping(t *testing.T, p *Pool, host string, ip netip.Addr) {
	t.Helper()
	if name, ok := p.LookBack(ip); !ok || name != host {
		t.Fatalf("lost reverse mapping: %s => %s (%v)", ip, name, ok)
	}
	if got := p.Lookup(host); got != ip {
		t.Fatalf("changed cached mapping: %s: %s != %s", host, got, ip)
	}
}
func TestWarrenCrashFreshCache(t *testing.T) {
	for _, prefix := range []string{"198.18.0.0/24", "2001:db8::/120"} {
		t.Run(prefix, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "cache.db")
			p, db := warrenPool(t, path, prefix)
			a, b := p.Lookup("a.example.test"), p.Lookup("b.example.test")
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			p, db = warrenPool(t, path, prefix)
			defer db.Close()
			warrenMapping(t, p, "a.example.test", a)
			warrenMapping(t, p, "b.example.test", b)
			next := p.Lookup("c.example.test")
			if !next.IsValid() || next == a || next == b {
				t.Fatal("reused a live cached address", next)
			}
			warrenMapping(t, p, "a.example.test", a)
			warrenMapping(t, p, "b.example.test", b)
		})
	}
}
func TestWarrenCrashAfterCheckpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	p, db := warrenPool(t, path, "198.18.0.0/24")
	a := p.Lookup("a.example.test")
	p.StoreState()
	b, c := p.Lookup("b.example.test"), p.Lookup("c.example.test")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	p, db = warrenPool(t, path, "198.18.0.0/24")
	defer db.Close()
	next := p.Lookup("d.example.test")
	if next == a || next == b || next == c {
		t.Fatal("stale checkpoint reused a cached address", next)
	}
	warrenMapping(t, p, "a.example.test", a)
	warrenMapping(t, p, "b.example.test", b)
	warrenMapping(t, p, "c.example.test", c)
}
func TestWarrenCrashAfterWrap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	p, db := warrenPool(t, path, "198.18.0.0/29")
	last := map[string]netip.Addr{}
	for i := 0; i < 8; i++ {
		name := fmt.Sprintf("n%d.example.test", i)
		ip := p.Lookup(name)
		if i >= 5 {
			last[name] = ip
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	p, db = warrenPool(t, path, "198.18.0.0/29")
	defer db.Close()
	for name, ip := range last {
		warrenMapping(t, p, name, ip)
	}
	next := p.Lookup("new.example.test")
	if next != last["n5.example.test"] {
		t.Fatal("wrong eviction after wrap", next)
	}
	warrenMapping(t, p, "n6.example.test", last["n6.example.test"])
	warrenMapping(t, p, "n7.example.test", last["n7.example.test"])
}
func TestWarrenPersistentWriteFailure(t *testing.T) {
	p, db := warrenPool(t, filepath.Join(t.TempDir(), "cache.db"), "198.18.0.0/24")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if ip := p.Lookup("must-not-answer.example.test"); ip.IsValid() {
		t.Fatal("returned an uncommitted DNS allocation", ip)
	}
	if p.offset != p.first.Prev() || p.cycle {
		t.Fatal("advanced allocator after failed transaction")
	}
}
