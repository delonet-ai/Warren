package lab

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"warren/core/state"
)

func cacheFixture(t *testing.T) (*state.Store, *PersistentBackend, *persistentRunner, state.View) {
	t.Helper()
	s, in, p, r := persistentFixture(t)
	g, e := s.Stage(in)
	if e != nil {
		t.Fatal(e)
	}
	v := state.View{Generation: g, EngineHome: filepath.Join(p.root, "generations", g.ID, "engine"), EnginePath: filepath.Join(p.root, "objects", in.EngineSHA256, "mihomo"), CacheRoot: filepath.Join(p.root, "cache")}
	v.EngineSHA256 = PatchedEngineSHA256
	return s, p, r, v
}

func TestCacheLossNeverBecomesNewInstallation(t *testing.T) {
	for _, kind := range []string{"missing", "empty", "invalid-db", "foreign-mode", "corrupt-identity", "lost-both"} {
		t.Run(kind, func(t *testing.T) {
			_, p, r, v := cacheFixture(t)
			if e := p.Activate(v); e != nil {
				t.Fatal(e)
			}
			if e := p.stopEngine(); e != nil {
				t.Fatal(e)
			}
			cache := filepath.Join(v.CacheRoot, "cache.db")
			marker := filepath.Join(v.CacheRoot, "identity.json")
			switch kind {
			case "missing", "lost-both":
				if e := os.Remove(cache); e != nil {
					t.Fatal(e)
				}
			case "empty":
				if e := os.Truncate(cache, 0); e != nil {
					t.Fatal(e)
				}
			case "invalid-db":
				r.badCache = true
			case "foreign-mode":
				if e := os.Chmod(cache, 0644); e != nil {
					t.Fatal(e)
				}
			case "corrupt-identity":
				if e := os.WriteFile(marker, []byte("{"), 0600); e != nil {
					t.Fatal(e)
				}
			}
			if kind == "lost-both" {
				// A committed installation is a second, independent witness.
				s, e := state.Open(p.root)
				if e != nil {
					t.Fatal(e)
				}
				if e := os.Remove(marker); e != nil {
					t.Fatal(e)
				}
				// Write public test journal metadata without starting any backend.
				data, e := os.ReadFile(filepath.Join(p.root, "state.json"))
				if e != nil {
					t.Fatal(e)
				}
				var rec state.Record
				if e = json.Unmarshal(data, &rec); e != nil {
					t.Fatal(e)
				}
				rec.Active = v.ID
				if e = os.WriteFile(filepath.Join(p.root, "state.json"), pretty(rec), 0600); e != nil {
					t.Fatal(e)
				}
				if _, e = s.Status(); e != nil {
					t.Fatal(e)
				}
			}
			before, _ := os.ReadFile(cache)
			starts := r.starts
			if e := p.Activate(v); e == nil {
				t.Fatal("lost or invalid cache recreated")
			}
			after, _ := os.ReadFile(cache)
			if !bytes.Equal(before, after) || r.starts != starts || r.capture {
				t.Fatal("failed cache admission changed data or started capture")
			}
			if kind == "missing" || kind == "lost-both" {
				if _, e := os.Stat(cache); !os.IsNotExist(e) {
					t.Fatal("missing cache created")
				}
			}
		})
	}
}

func TestDNSAndCacheBindingAreRequiredBeforeCapture(t *testing.T) {
	for _, kind := range []string{"dns-error", "missing-link", "replaced-link"} {
		t.Run(kind, func(t *testing.T) {
			_, p, r, v := cacheFixture(t)
			if e := p.Activate(v); e != nil {
				t.Fatal(e)
			}
			if kind == "dns-error" {
				p.probeDNS = func(state.View, bool) error { return errors.New("DNS unavailable") }
			} else {
				link := filepath.Join(p.work, v.ID, "cache.db")
				if e := os.Remove(link); e != nil {
					t.Fatal(e)
				}
				if kind == "replaced-link" {
					if e := os.WriteFile(link, make([]byte, 32768), 0600); e != nil {
						t.Fatal(e)
					}
				}
			}
			if e := p.Probe(v); e == nil || r.capture {
				t.Fatal("API/HTTP health accepted a broken DNS/cache path")
			}
		})
	}
}
