package lab

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"warren/core/routing"
	"warren/core/state"
)

type cacheIdentity struct {
	Version      int    `json:"version"`
	Installation string `json:"installation"`
}

func cacheMetadata(path string) (os.FileInfo, error) {
	f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if e != nil {
		return nil, failure(5, "FakeIP-кэш недоступен; нужна сохранённая копия")
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return nil, e
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != uint32(os.Geteuid()) || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() < 8192 || st.Size() > 80<<20 {
		return nil, failure(5, "неверные размер, тип или права FakeIP-кэша")
	}
	return st, nil
}
func (p *PersistentBackend) cacheIdentity(root string) error {
	b, e := privateFile(filepath.Join(root, "identity.json"), 4096)
	if e != nil {
		return e
	}
	var identity cacheIdentity
	if routing.DecodeObject(b, &identity) != nil || identity.Version != 1 || identity.Installation != p.binding.Installation {
		return failure(5, "утрачена или повреждена идентичность FakeIP-кэша")
	}
	return nil
}

// The writer lock is held and the old engine has stopped. The sticky identity
// is durable BEFORE initialization, so a lost sole copy never becomes a fresh
// installation on retry. An interrupted first initialization needs repair too.
func (p *PersistentBackend) prepareCache(v state.View) error {
	if v.CacheRoot != filepath.Join(p.root, "cache") {
		return failure(2, "неверный корень FakeIP-кэша")
	}
	if e := privateDir(v.CacheRoot); e != nil {
		return e
	}
	marker := filepath.Join(v.CacheRoot, "identity.json")
	cache := filepath.Join(v.CacheRoot, "cache.db")
	if _, e := os.Lstat(marker); os.IsNotExist(e) {
		_, ce := os.Lstat(cache)
		if ce != nil && !os.IsNotExist(ce) {
			return ce
		}
		s, e := state.Open(p.root)
		if e != nil {
			return e
		}
		snap, e := s.Status()
		if e != nil {
			return e
		}
		if os.IsNotExist(ce) && snap.Record.Active != "" {
			return failure(5, "FakeIP-кэш активной установки утрачен; автоматический сброс запрещён")
		}
		if ce == nil {
			// Only a verified DB from a recorded active lab installation can be
			// adopted when migrating from the preceding engine/core image.
			if snap.Record.Active == "" {
				return failure(5, "неизвестный FakeIP-кэш без идентичности")
			}
			if e = p.checkCache(v); e != nil {
				return e
			}
		}
		if e = atomicPrivate(marker, pretty(cacheIdentity{1, p.binding.Installation})); e != nil {
			return e
		}
		if os.IsNotExist(ce) {
			if _, e = p.c.run([]string{v.EnginePath, "-warren-cache-init", cache}, nil); e != nil {
				return failure(5, "первичная инициализация FakeIP-кэша не подтверждена")
			}
		}
	} else if e != nil {
		return e
	}
	if e := p.cacheIdentity(v.CacheRoot); e != nil {
		return e
	}
	return p.checkCache(v)
}
func (p *PersistentBackend) checkCache(v state.View) error {
	cache := filepath.Join(v.CacheRoot, "cache.db")
	if _, e := cacheMetadata(cache); e != nil {
		return e
	}
	// bbolt stays in the external engine, whose bounded checker process opens
	// an existing DB read-only, without listeners, config parsing or repair.
	if _, e := p.c.run([]string{v.EnginePath, "-warren-cache-check", cache}, nil); e != nil {
		return failure(5, "FakeIP-кэш повреждён или занят; автоматический сброс запрещён")
	}
	return nil
}
func (p *PersistentBackend) cacheLinked(id string) error {
	root := filepath.Join(p.root, "cache")
	if e := privateDir(root); e != nil {
		return e
	}
	if e := p.cacheIdentity(root); e != nil {
		return e
	}
	cache := filepath.Join(root, "cache.db")
	target, e := cacheMetadata(cache)
	if e != nil {
		return e
	}
	link := filepath.Join(p.work, id, "cache.db")
	value, e := os.Readlink(link)
	if e != nil || value != cache {
		return failure(5, "движок потерял связь с постоянным FakeIP-кэшем")
	}
	linked, e := os.Stat(link)
	if e != nil || !os.SameFile(target, linked) {
		return failure(5, "FakeIP-кэш подменён во время запуска")
	}
	return nil
}
func (p *PersistentBackend) dnsProbe(v state.View, fresh bool) error {
	if p.probeDNS != nil {
		return p.probeDNS(v, fresh)
	}
	host := "warren-" + p.binding.Installation + ".invalid."
	if fresh {
		b := make([]byte, 16)
		if _, e := rand.Read(b); e != nil {
			return e
		}
		host = hex.EncodeToString(b) + "." + host
	}
	resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		if strings.HasPrefix(network, "tcp") {
			network = "tcp4"
		} else {
			network = "udp4"
		}
		return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(p.binding.LANIP, "1053"))
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ips, e := resolver.LookupNetIP(ctx, "ip4", host)
	if e != nil || len(ips) != 1 || !netip.MustParsePrefix("198.18.0.0/16").Contains(ips[0]) {
		return failure(5, "DNS/FakeIP не подтвердил готовность постоянного кэша")
	}
	return nil
}
