package cachefile

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/metacubex/bbolt"
	C "github.com/metacubex/mihomo/constant"
)

func TestWarrenCacheCheckChild(t *testing.T) {
	if path := os.Getenv("WARREN_CACHE_CHECK_CHILD"); path != "" {
		if WarrenCheck(path) != nil {
			os.Exit(4)
		}
		os.Exit(0)
	}
}

func TestWarrenCacheCorruptionNeverRepairsOrCreates(t *testing.T) {
	for _, kind := range []string{"missing", "empty", "garbage", "meta-pages", "data-page", "mode", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "cache.db")
			if kind != "missing" {
				if e := WarrenInit(path); e != nil {
					t.Fatal(e)
				}
			}
			switch kind {
			case "empty":
				if e := os.Truncate(path, 0); e != nil {
					t.Fatal(e)
				}
			case "garbage":
				if e := os.WriteFile(path, bytes.Repeat([]byte{0x55}, 32768), 0600); e != nil {
					t.Fatal(e)
				}
			case "meta-pages":
				f, e := os.OpenFile(path, os.O_WRONLY, 0)
				if e != nil {
					t.Fatal(e)
				}
				_, e = f.WriteAt(make([]byte, 8192), 0)
				f.Close()
				if e != nil {
					t.Fatal(e)
				}
			case "data-page":
				db, e := bbolt.Open(path, 0600, &bbolt.Options{Timeout: time.Second})
				if e != nil {
					t.Fatal(e)
				}
				e = db.Update(func(tx *bbolt.Tx) error {
					b, e := tx.CreateBucket([]byte("fixture"))
					if e != nil {
						return e
					}
					return b.Put([]byte("k"), []byte("v"))
				})
				if e != nil {
					t.Fatal(e)
				}
				page := db.Info().PageSize
				db.Close()
				// The latest root points at this page; retain its header and change
				// the leaf item count to an impossible value. Check must reject it.
				f, e := os.OpenFile(path, os.O_WRONLY, 0)
				if e != nil {
					t.Fatal(e)
				}
				_, e = f.WriteAt([]byte{0xff, 0xff}, int64(4*page+10))
				f.Close()
				if e != nil {
					t.Fatal(e)
				}
			case "mode":
				if e := os.Chmod(path, 0644); e != nil {
					t.Fatal(e)
				}
			case "symlink":
				if e := os.Rename(path, path+".real"); e != nil {
					t.Fatal(e)
				}
				if e := os.Symlink(path+".real", path); e != nil {
					t.Fatal(e)
				}
			}
			before, _ := os.ReadFile(path)
			exe, e := os.Executable()
			if e != nil {
				t.Fatal(e)
			}
			cmd := exec.Command(exe, "-test.run=^TestWarrenCacheCheckChild$")
			cmd.Env = append(os.Environ(), "WARREN_CACHE_CHECK_CHILD="+path)
			if e := cmd.Run(); e == nil {
				t.Fatal("invalid cache accepted")
			}
			after, _ := os.ReadFile(path)
			if !bytes.Equal(before, after) {
				t.Fatal("checker changed source")
			}
			if kind == "missing" {
				if _, e := os.Lstat(path); !os.IsNotExist(e) {
					t.Fatal("checker created missing cache")
				}
			}
		})
	}
}

func TestWarrenCacheInitExclusiveAndRuntimePreservesCorruptSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	if e := WarrenInit(path); e != nil {
		t.Fatal(e)
	}
	if e := WarrenCheck(path); e != nil {
		t.Fatal(e)
	}
	before, _ := os.ReadFile(path)
	if e := WarrenInit(path); e == nil {
		t.Fatal("initializer overwrote existing cache")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("initializer modified existing cache")
	}
	bad := bytes.Repeat([]byte{0x55}, 32768)
	if e := os.WriteFile(path, bad, 0600); e != nil {
		t.Fatal(e)
	}
	C.SetHomeDir(filepath.Dir(path))
	initCache()
	if defaultCache.DB != nil {
		defaultCache.DB.Close()
		t.Fatal("runtime recreated corrupt cache")
	}
	after, _ = os.ReadFile(path)
	if !bytes.Equal(bad, after) {
		t.Fatal("runtime removed or repaired corrupt source")
	}
}
